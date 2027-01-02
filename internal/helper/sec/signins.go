package sec

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/ops"
)

// Who writes the lines. The journal notes number and program of every writer
// by itself. sshd, login and su write as root; sudo writes with the number of
// the person who calls it. Therefore the account of a sudo line is taken from
// that number and never from its text: with a program of the same name a
// person can at most make up a line about themself.
var bySignin = append(slices.Clone(bySSH), "+", "_UID=0", "_COMM=login", "+", "_UID=0", "_COMM=su", "+", "_COMM=sudo")

var (
	opened   = regexp.MustCompile(`^pam_unix\((login|su|su-l):session\): session opened for user ([^\s(]+)(?:\(uid=\d+\))? by ([^\s(]*)\(uid=(\d+)\)$`)
	shut     = regexp.MustCompile(`^pam_unix\((?:sshd|login|su|su-l|sudo|sudo-i):session\): session closed for user \S+$`)
	consoleN = regexp.MustCompile(`^(?:ROOT LOGIN|LOGIN) ON (\S+)`)
	consoleF = regexp.MustCompile(`^FAILED LOGIN \(\d+\) ON '(?:/dev/)?([a-zA-Z0-9/]+)'`)
	suFailed = regexp.MustCompile(`^FAILED SU \(to ([^\s)]+)\) (\S+) on (\S+)$`)
	sudoLine = regexp.MustCompile(`^\s*\S+ : (?:(.*?) ; )?(?:TTY=(\S+) ; )?PWD=.*? ; USER=(\S+) ; (?:GROUP=\S+ ; )?(?:ENV=.*? ; )?COMMAND=(.*)$`)
	plainTTY = regexp.MustCompile(`^[a-zA-Z0-9/]{1,20}$`)
	plainCmd = regexp.MustCompile(`^(?:/[A-Za-z0-9._+@/-]{1,200}|list|validate|sudoedit)$`)
)

type record struct {
	line
	uid  int
	comm string
	ref  string
}

func (h *helper) signinLines(ctx context.Context, words ...string) ([]record, error) {
	args := append([]string{journalctl, "--output=json", "--output-fields=MESSAGE,_UID,_COMM,_PID,_BOOT_ID", "--no-pager", "--quiet", "--lines=" + strconv.Itoa(mostLines)}, words...)
	out, err := h.run(ctx, "", append(args, bySignin...)...)
	if err != nil {
		return nil, fault.New(503, "SEC-NO-RECORDS", "The sign-in records of this server could not be read.", "Look at the details.").WithDetail(said(out, err))
	}
	var l []record
	for s := range strings.Lines(out) {
		var x struct {
			Cursor  string `json:"__CURSOR"`
			At      string `json:"__REALTIME_TIMESTAMP"`
			Message any    `json:"MESSAGE"`
			UID     string `json:"_UID"`
			Comm    string `json:"_COMM"`
			PID     string `json:"_PID"`
			Boot    string `json:"_BOOT_ID"`
		}
		if json.Unmarshal([]byte(s), &x) != nil {
			continue
		}
		n, _ := strconv.ParseInt(x.At, 10, 64)
		uid, err := strconv.Atoi(x.UID)
		if err != nil {
			uid = -1
		}
		text, _ := x.Message.(string)
		l = append(l, record{line{x.Cursor, time.UnixMicro(n).UTC(), text}, uid, x.Comm, x.Boot[:min(8, len(x.Boot))] + "-" + x.PID})
	}
	return l, nil
}

func (h *helper) signins(c *ops.Call, in secapi.SigninsIn) (out secapi.Signins, err error) {
	out.Signins, out.Ended, out.Tried, out.Mark = []secapi.Signin{}, []secapi.Ended{}, []secapi.Tried{}, in.After
	var words []string
	switch {
	case in.After != "":
		if len(in.After) > 400 || !markForm.MatchString(in.After) {
			return out, fault.Invalid("after", "This mark is not one of the records.")
		}
		words = append(words, "--after-cursor="+in.After)
	case in.Since.IsZero() || h.now().Sub(in.Since) > 366*24*time.Hour:
		return out, fault.Invalid("since", "Choose a time within the last year.")
	default:
		words = append(words, "--since=@"+strconv.FormatInt(in.Since.Unix(), 10))
	}
	l, err := h.signinLines(c, words...)
	if err != nil {
		return out, err
	}
	all, err := h.sys.All()
	if err != nil {
		return out, err
	}
	out.Cut = len(l) >= mostLines
	out.Signins, out.Ended, out.Tried = readSignins(l, all)
	if len(l) > 0 {
		out.Mark = l[len(l)-1].mark
	}
	// This line is also the proof that there were records now; see gaps.
	c.Log.Info("sign-in records read", "lines", len(l))
	return out, nil
}

func readSignins(l []record, all []accounts.Account) (in []secapi.Signin, ends []secapi.Ended, tried []secapi.Tried) {
	in, ends, tried = []secapi.Signin{}, []secapi.Ended{}, []secapi.Tried{}
	name := func(uid int) string {
		for _, a := range all {
			if a.UID == uid {
				return a.Name
			}
		}
		return "#" + strconv.Itoa(uid)
	}
	days := map[string][]line{}
	tty := func(s string) string {
		if s = strings.TrimPrefix(s, "/dev/"); plainTTY.MatchString(s) {
			return s
		}
		return ""
	}
	for _, x := range l {
		switch {
		case strings.HasPrefix(x.comm, "sshd"):
			if m := accepted.FindStringSubmatch(x.text); m != nil {
				if from, err := netip.ParseAddr(m[3]); err == nil {
					method, _, _ := strings.Cut(m[1], "/")
					in = append(in, secapi.Signin{Ref: x.ref, Kind: secapi.ViaSSH, At: x.at, Account: m[2], From: from.Unmap(), Method: method, Fingerprint: m[5]})
				}
			} else if shut.MatchString(x.text) {
				ends = append(ends, secapi.Ended{Ref: x.ref, At: x.at})
			} else {
				d := x.at.Format("2006-01-02")
				days[d] = append(days[d], x.line)
			}
		case x.comm == "login":
			if m := opened.FindStringSubmatch(x.text); m != nil {
				in = append(in, secapi.Signin{Ref: x.ref, Kind: secapi.ViaConsole, At: x.at, Account: m[2], Method: "password"})
			} else if m := consoleN.FindStringSubmatch(x.text); m != nil {
				if i := len(in) - 1; i >= 0 && in[i].Ref == x.ref {
					in[i].TTY = tty(m[1])
				}
			} else if m := consoleF.FindStringSubmatch(x.text); m != nil {
				// The name was typed by a stranger and can be a password.
				in = append(in, secapi.Signin{Ref: x.ref, Kind: secapi.ViaConsole, At: x.at, TTY: tty(m[1]), Failed: true})
			} else if shut.MatchString(x.text) {
				ends = append(ends, secapi.Ended{Ref: x.ref, At: x.at})
			}
		case x.comm == "su" && x.uid == 0:
			if m := opened.FindStringSubmatch(x.text); m != nil {
				who, err := strconv.Atoi(m[4])
				if err != nil {
					continue
				}
				in = append(in, secapi.Signin{Ref: x.ref, Kind: secapi.ViaRaise, At: x.at, Account: name(who), As: m[2], Program: "su"})
			} else if m := suFailed.FindStringSubmatch(x.text); m != nil && accounts.ValidName(m[2]) {
				in = append(in, secapi.Signin{Ref: x.ref, Kind: secapi.ViaRaise, At: x.at, Account: m[2], As: m[1], Program: "su", TTY: tty(m[3]), Failed: true})
			} else if shut.MatchString(x.text) {
				ends = append(ends, secapi.Ended{Ref: x.ref, At: x.at})
			}
		case x.comm == "sudo":
			if m := sudoLine.FindStringSubmatch(x.text); m != nil {
				if t, ok := strings.CutPrefix(m[1], "TTY="); ok {
					m[1], m[2] = "", t // the first part is only there after a refusal
				}
				program, _, _ := strings.Cut(m[4], " ")
				if !plainCmd.MatchString(program) {
					program = ""
				}
				s := secapi.Signin{Ref: x.ref, Kind: secapi.ViaRaise, At: x.at, Account: name(x.uid), As: m[3], Program: program, TTY: tty(m[2]), Failed: m[1] != ""}
				if !accounts.ValidName(s.As) {
					s.As = ""
				}
				in = append(in, s)
			} else if shut.MatchString(x.text) {
				ends = append(ends, secapi.Ended{Ref: x.ref, At: x.at})
			}
		}
	}
	for d, l := range days {
		f, _ := count(l)
		for _, x := range f {
			n := 0
			for _, y := range l {
				if m := failed.FindStringSubmatch(y.text); m != nil && m[2] == x.From.String() {
					n++
				}
			}
			tried = append(tried, secapi.Tried{Day: d, From: x.From, Count: max(n, len(x.At)), Accounts: x.Accounts})
		}
	}
	slices.SortFunc(tried, func(a, b secapi.Tried) int {
		if a.Day != b.Day {
			return strings.Compare(a.Day, b.Day)
		}
		return a.From.Compare(b.From)
	})
	return in, ends, tried
}

const mostSpans = 400

// gaps looks at times in which NOVA itself has written a line. A span without
// any record of any program means that somebody has removed them.
func (h *helper) gaps(c *ops.Call, in secapi.GapsIn) (out secapi.Gaps, err error) {
	out.Empty = []secapi.Span{}
	if len(in.Spans) > mostSpans {
		return out, fault.Invalid("spans", "These are too many times at once.")
	}
	one := func(words ...string) (time.Time, error) {
		s, err := h.run(c, "", append([]string{journalctl, "--output=json", "--output-fields=_PID", "--no-pager", "--quiet"}, words...)...)
		if err != nil {
			return time.Time{}, fault.New(503, "SEC-NO-RECORDS", "The sign-in records of this server could not be read.", "Look at the details.").WithDetail(said(s, err))
		}
		var x struct {
			At string `json:"__REALTIME_TIMESTAMP"`
		}
		first, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
		if first == "" {
			return time.Time{}, nil
		}
		if err := json.Unmarshal([]byte(first), &x); err != nil {
			return time.Time{}, err
		}
		n, err := strconv.ParseInt(x.At, 10, 64)
		return time.UnixMicro(n).UTC(), err
	}
	if out.Since, err = one("--lines=+1"); err != nil {
		return out, err
	}
	st, e := os.Stat(h.path("/var/log/journal"))
	out.Lasting = e == nil && st.IsDir()
	for _, s := range in.Spans {
		if s.From.IsZero() || !s.To.After(s.From) || s.To.Sub(s.From) > 24*time.Hour || s.To.After(h.now().Add(time.Minute)) {
			return out, fault.Invalid("spans", "Choose times of at most one day that are over.")
		}
		if s.From.Before(out.Since) {
			continue // older than the records; not a gap inside of them
		}
		t, err := one("--lines=1", "--since=@"+strconv.FormatInt(s.From.Unix(), 10), "--until=@"+strconv.FormatInt(s.To.Unix(), 10))
		if err != nil {
			return out, err
		}
		if t.IsZero() {
			out.Empty = append(out.Empty, s)
		}
	}
	return out, nil
}

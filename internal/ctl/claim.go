package ctl

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/diag"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/ins"
)

func init() {
	add("claim-code", Command{Help: "create the one-time code that makes you the owner of this server", Run: claimCode})
	add("recover", Command{Help: "reset the sign-in methods of an owner who is locked out", Run: recoverOwner})
	add("status", Command{Help: "show whether NOVA runs and has an owner", Run: status})
	add("doctor", Command{Help: "find out why the page cannot be opened", Run: doctor})
}

// caller gathers what this SSH session knows. sudo removes the variables of
// the session, so the processes above are asked as well.
func caller() ins.CodeIn {
	in := ins.CodeIn{Account: os.Getenv("SUDO_USER"), SSHPort: 22}
	conn := os.Getenv("SSH_CONNECTION")
	for pid := os.Getppid(); conn == "" && pid > 1; {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
		for _, v := range strings.Split(string(b), "\x00") {
			if x, ok := strings.CutPrefix(v, "SSH_CONNECTION="); ok {
				conn = x
			}
		}
		st, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			break
		}
		// "pid (name) state parent ...": the name may contain anything.
		f := strings.Fields(string(st[strings.LastIndexByte(string(st), ')')+1:]))
		if len(f) < 2 {
			break
		}
		if pid, err = strconv.Atoi(f[1]); err != nil {
			break
		}
	}
	if f := strings.Fields(conn); len(f) == 4 {
		in.Address = f[2]
		in.SSHPort, _ = strconv.Atoi(f[3])
	}
	return in
}

func tunnel(in ins.CodeIn) string {
	port, who, addr, extra := diag.Port(), in.Account, in.Address, ""
	if who == "" {
		who = "YOUR-ACCOUNT"
	}
	if addr == "" {
		addr = "ADDRESS-OF-THIS-SERVER"
	}
	if in.SSHPort != 22 && in.SSHPort != 0 {
		extra = fmt.Sprintf(" -p %d", in.SSHPort)
	}
	// The second port carries the previews. The gate knows itself only by this
	// number, so it is the same on both ends.
	gate := diag.PreviewPort()
	return fmt.Sprintf("ssh -N -L %d:localhost:%d -L %d:localhost:%d%s %s@%s", port, port, gate, gate, extra, who, addr)
}

func showCode(e *Env, in ins.CodeIn, c ins.CodeOut) {
	fmt.Fprintf(e.Out, "\n  %s\n\n", c.Code)
	fmt.Fprintf(e.Out, "This code works once, until %s. Earlier codes no longer work.\n\n", core.ParseTime(c.ExpiresAt).Local().Format("15:04"))
	fmt.Fprintf(e.Out, "1. On your own computer, open a second terminal, run this and leave it open:\n\n   %s\n\n", tunnel(in))
	fmt.Fprintf(e.Out, "2. Open this address in your browser and enter the code:\n\n   http://localhost:%d/\n\n", diag.Port())
	fmt.Fprintf(e.Out, "   Or open it with the code already filled in:\n   http://localhost:%d/#claim=%s\n", diag.Port(), c.Code)
}

func claimCode(e *Env, args []string) error {
	if err := parse(e.flags("claim-code"), args); err != nil {
		return err
	}
	if err := e.needRoot(); err != nil {
		return err
	}
	in := caller()
	var out ins.CodeOut
	err := e.Local("ins.claim-code", in, &out)
	if f := (*fault.Fault)(nil); errors.As(err, &f) && f.Code == "INS-05-E3" {
		return fault.New(409, f.Code, f.Message, "If you are locked out, run `sudo nova recover`. If you did not claim this server yourself, treat it as compromised.")
	}
	if err != nil {
		return err
	}
	if out.Kind == "reset" {
		fmt.Fprintf(e.Out, "New code to finish the recovery on %s:\n", out.Server)
	} else {
		fmt.Fprintf(e.Out, "Code to become the owner of %s:\n", out.Server)
	}
	showCode(e, in, out)
	return nil
}

func recoverOwner(e *Env, args []string) error {
	f := e.flags("recover")
	person := f.String("person", "", "user name of the owner (needed if there are several)")
	ownership := f.Bool("ownership", false, "take the ownership back: every other owner is suspended")
	keep := f.Bool("keep-sessions", false, "do not sign other people out")
	reason := f.String("reason", "", "text for the audit log")
	server := f.String("server", "", "name of this server, instead of typing it when asked")
	if err := parse(f, args); err != nil {
		return err
	}
	if err := e.needRoot(); err != nil {
		return err
	}
	var st ins.StatusOut
	err := e.Local("ins.status", struct{}{}, &st)
	if errors.Is(err, errAway) {
		x := fault.Spec("IAM-10-E1")
		x.Next = "Run `sudo nova doctor` to see what is wrong, then start this again."
		return x
	}
	if err != nil {
		return err
	}
	if len(st.Owners) == 0 {
		return fault.New(409, "IAM-NO-OWNER", "This server has no owner yet.", "Run `sudo nova claim-code` instead.")
	}
	who := *person
	if who == "" {
		if len(st.Owners) > 1 {
			return fault.New(422, "IAM-WHICH-OWNER", "This server has several owners: "+strings.Join(st.Owners, ", ")+".", "Name one with --person.")
		}
		who = st.Owners[0]
	}
	fmt.Fprintf(e.Out, "Server:   %s\nOwner:    %s\n\n", st.Server, who)
	fmt.Fprintln(e.Out, "This removes all passkeys, the password, the authenticator apps and the recovery codes of this person.")
	if *ownership && len(st.Owners) > 1 {
		fmt.Fprintln(e.Out, "It suspends all other owners.")
	}
	if !*keep {
		fmt.Fprintln(e.Out, "It signs everyone out.")
	}
	fmt.Fprintln(e.Out, "Programs, projects and terminals keep running. This cannot be reversed.")
	name := *server
	if name == "" {
		fmt.Fprint(e.Out, "\nType the name of the server to continue: ")
		line, err := bufio.NewReader(e.In).ReadString('\n')
		if err != nil && line == "" {
			fmt.Fprintln(e.Out)
			return fault.Spec("IAM-10-E2")
		}
		name = strings.TrimSpace(line)
	}
	in := caller()
	var out ins.RecoverOut
	if err := e.Local("iam.recover", ins.RecoverIn{CodeIn: in, Server: name, Person: who, Ownership: *ownership, SignOut: !*keep, Reason: *reason}, &out); err != nil {
		return err
	}
	fmt.Fprintln(e.Out, "\nDone. The other owners are told. Code to set up new sign-in methods:")
	showCode(e, in, out.CodeOut)
	return nil
}

func status(e *Env, args []string) error {
	if err := parse(e.flags("status"), args); err != nil {
		return err
	}
	if err := e.needRoot(); err != nil {
		return err
	}
	var st ins.StatusOut
	if err := e.Local("ins.status", struct{}{}, &st); err != nil {
		return err
	}
	fmt.Fprintf(e.Out, "NOVA %s on %s\n", st.Version, st.Server)
	switch {
	case st.State == "claimed":
		fmt.Fprintln(e.Out, "Owner:", strings.Join(st.Owners, ", "))
	case st.State == "reset-requested" && st.CodeUntil == "":
		fmt.Fprintln(e.Out, "A recovery was started and its code has expired. Run `sudo nova claim-code`.")
	case st.CodeUntil != "":
		fmt.Fprintln(e.Out, "A code waits until", core.ParseTime(st.CodeUntil).Local().Format("15:04")+". It is shown only once; `sudo nova claim-code` creates another.")
	default:
		fmt.Fprintln(e.Out, "No owner yet. Run `sudo nova claim-code`.")
	}
	return nil
}

// words of a finding: what it is, and what to do.
var words = map[string][2]string{
	"ssh/answers":             {"The SSH server answers.", ""},
	"ssh/silent":              {"No SSH server answers on port %[port]v.", "If your SSH server uses another port, name it with --ssh-port. Otherwise start it with `sudo systemctl start ssh`."},
	"forwarding/allowed":      {"The SSH server allows tunnels.", ""},
	"forwarding/forbidden":    {"This server's SSH settings do not allow tunnels.", "Set `AllowTcpForwarding local` in /etc/ssh/sshd_config and run `sudo systemctl reload ssh`. Keep this session open until a second one works."},
	"forwarding/unknown":      {"The settings of the SSH server could not be read.", ""},
	"front-door/answers":      {"NOVA answers on port %[port]v.", ""},
	"front-door/refused":      {"Nothing listens on port %[port]v.", "Run `sudo systemctl restart nova-web`, then `sudo journalctl -u nova-web -n 30`."},
	"front-door/silent":       {"Port %[port]v does not answer in time.", "Run `sudo systemctl restart nova-web`."},
	"front-door/wrong-answer": {"Something answers on port %[port]v, but not NOVA as a whole.", "Run `sudo systemctl restart nova-core nova-web`. If it stays, another program uses the port: `sudo ss -ltnp`."},
	"parts/answer":            {"All parts of NOVA answer.", ""},
	"parts/missing":           {"These parts of NOVA do not answer: %[missing]v.", "Run `sudo systemctl restart nova-core nova-helper.socket nova-broker.socket`."},
	"parts/no-right":          {"The parts of NOVA can only be asked with sudo.", ""},
	"disk/space":              {"There is enough space on the disk.", ""},
	"disk/nearly-full":        {"The disk is nearly full.", "Free some space soon."},
	"disk/full":               {"The disk is full, so NOVA cannot store anything.", "Free some space, for example with `sudo journalctl --vacuum-size=200M`."},
	"disk/unknown":            {"The disk could not be measured.", ""},
	"clock/compared":          {"The clock is compared with a time source.", ""},
	"clock/not-compared":      {"The clock is not compared with a time source, so sign-in codes could be refused.", "Run `sudo timedatectl set-ntp true`."},
	"clock/unknown":           {"The clock could not be checked.", ""},
}

func doctor(e *Env, args []string) error {
	f := e.flags("doctor")
	port := f.Int("ssh-port", 22, "port of the SSH server")
	if err := parse(f, args); err != nil {
		return err
	}
	if in := caller(); *port == 22 && in.SSHPort > 0 {
		*port = in.SSHPort
	}
	start := time.Now()
	list := diag.Run(e, e.Dirs, *port, "")
	mark := map[diag.State]string{diag.OK: "ok     ", diag.Warn: "careful", diag.Broken: "BROKEN ", diag.Unknown: "unknown"}
	for _, l := range list {
		fmt.Fprintf(e.Out, "  %s  %s\n", mark[l.State], say(words[l.ID+"/"+l.Finding][0], l))
	}
	first, n := diag.First(list)
	fmt.Fprintln(e.Out)
	if first == nil {
		fmt.Fprintf(e.Out, "The server is fine (%.1f s). If the page still does not open, the tunnel is missing. On your own computer:\n\n   %s\n", time.Since(start).Seconds(), tunnel(caller()))
		return nil
	}
	if n > 1 {
		fmt.Fprintf(e.Out, "%d problems were found. Fix this one first.\n", n)
	}
	fmt.Fprintln(e.Out, say(words[first.ID+"/"+first.Finding][0], *first))
	fmt.Fprintln(e.Out, words[first.ID+"/"+first.Finding][1])
	return errors.New("the way to NOVA is broken")
}

func say(s string, l diag.Link) string {
	for k, v := range l.Data {
		x := fmt.Sprint(v)
		if list, ok := v.([]string); ok {
			x = strings.Join(list, ", ")
		}
		s = strings.ReplaceAll(s, "%["+k+"]v", x)
	}
	return s
}

package unitfile

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kinds of values.
const (
	Choice   = "choice"
	Bool     = "bool"
	Duration = "duration"
	Size     = "size"
	Number   = "number"
	Free     = "text"
	Units    = "units"
	Paths    = "paths"
	Variable = "variable"
	Program  = "program"
	Account  = "account"
	Trigger  = "trigger" // the times of a timer; they are cleared together
	Exits    = "exits"
)

// Known is one setting. Offered ones may stand in an addition that NOVA
// writes; the others are only explained.
type Known struct {
	Section string   `json:"section"`
	Key     string   `json:"key"`
	Kind    string   `json:"kind"`
	List    bool     `json:"list"`
	Values  []string `json:"values,omitempty"`
	Min     int      `json:"min,omitempty"`
	Max     int      `json:"max,omitempty"`
	Offered bool     `json:"offered"`
}

// Settings that NOVA never writes, although systemd knows them, lead past the
// account of a service or read files with full rights: EnvironmentFile,
// LoadCredential, BindPaths, Root*, Mount*, AmbientCapabilities, Delegate,
// SuccessAction, FailureAction, PermissionsStartOnly, …
var table = func() []Known {
	c := func(s, k string, v ...string) Known {
		return Known{Section: s, Key: k, Kind: Choice, Values: v, Offered: true}
	}
	o := func(s, kind string, keys ...string) (l []Known) {
		for _, k := range keys {
			l = append(l, Known{Section: s, Key: k, Kind: kind, Offered: true})
		}
		return l
	}
	lists := func(l []Known) []Known {
		for i := range l {
			l[i].List = true
		}
		return l
	}
	shown := func(l []Known) []Known {
		for i := range l {
			l[i].Offered = false
		}
		return l
	}
	n := func(s, k string, lo, hi int) Known {
		return Known{Section: s, Key: k, Kind: Number, Min: lo, Max: hi, Offered: true}
	}
	return slices.Concat(
		o("Unit", Free, "Description"),
		lists(o("Unit", Free, "Documentation")),
		lists(o("Unit", Units, "After", "Before", "Wants", "Requires", "BindsTo", "PartOf", "Conflicts")),
		lists(o("Unit", Paths, "RequiresMountsFor", "ConditionPathExists")),
		o("Unit", Duration, "StartLimitIntervalSec"),
		[]Known{n("Unit", "StartLimitBurst", 0, 1000)},
		shown(lists(o("Unit", Units, "OnFailure", "OnSuccess", "Requisite", "Upholds"))),
		shown(o("Unit", Free, "FailureAction", "SuccessAction", "StartLimitAction", "DefaultDependencies", "ConditionVirtualization", "ConditionKernelCommandLine", "ConditionUser", "ConditionCapability", "ConditionDirectoryNotEmpty", "AssertPathExists", "StopWhenUnneeded", "RefuseManualStart", "RefuseManualStop", "AllowIsolate", "IgnoreOnIsolate", "JobTimeoutSec")),

		[]Known{
			c("Service", "Type", "simple", "exec", "forking", "oneshot", "notify", "notify-reload", "dbus", "idle"),
			c("Service", "Restart", "no", "on-success", "on-failure", "on-abnormal", "on-watchdog", "on-abort", "always"),
			c("Service", "KillMode", "control-group", "mixed", "process", "none"),
			c("Service", "NotifyAccess", "none", "main", "exec", "all"),
			c("Service", "OOMPolicy", "continue", "stop", "kill"),
			c("Service", "ProtectSystem", "no", "yes", "full", "strict"),
			c("Service", "ProtectHome", "no", "yes", "read-only", "tmpfs"),
			c("Service", "ProtectProc", "default", "noaccess", "invisible", "ptraceable"),
			c("Service", "StandardOutput", "journal", "null", "inherit"),
			c("Service", "StandardError", "journal", "null", "inherit"),
			n("Service", "Nice", -20, 19), n("Service", "CPUWeight", 1, 10000), n("Service", "IOWeight", 1, 10000), n("Service", "OOMScoreAdjust", -1000, 1000),
			n("Service", "RestartSteps", 0, 100), n("Service", "LimitNOFILE", 64, 1<<30), n("Service", "LimitNPROC", 1, 1<<30), n("Service", "TasksMax", 1, 1<<30),
			{Section: "Service", Key: "CPUQuota", Kind: "percent", Min: 1, Max: 100000, Offered: true},
			{Section: "Service", Key: "UMask", Kind: "mode", Offered: true},
			{Section: "Service", Key: "User", Kind: Account, Offered: true},
			{Section: "Service", Key: "WorkingDirectory", Kind: Paths, Offered: true},
			{Section: "Service", Key: "KillSignal", Kind: Choice, Values: []string{"SIGTERM", "SIGINT", "SIGQUIT", "SIGHUP", "SIGUSR1", "SIGUSR2", "SIGWINCH", "SIGKILL"}, Offered: true},
			{Section: "Service", Key: "Environment", Kind: Variable, List: true, Offered: true},
		},
		o("Service", Duration, "RestartSec", "RestartMaxDelaySec", "TimeoutStartSec", "TimeoutStopSec", "TimeoutSec", "RuntimeMaxSec", "WatchdogSec"),
		o("Service", Size, "MemoryMax", "MemoryHigh", "MemoryLow", "MemoryMin", "MemorySwapMax"),
		o("Service", Bool, "RemainAfterExit", "GuessMainPID", "SendSIGKILL", "NoNewPrivileges", "PrivateTmp", "PrivateDevices", "PrivateNetwork", "PrivateUsers", "ProtectKernelTunables", "ProtectKernelModules",
			"ProtectKernelLogs", "ProtectControlGroups", "ProtectClock", "ProtectHostname", "RestrictRealtime", "RestrictSUIDSGID", "RestrictNamespaces", "LockPersonality", "MemoryDenyWriteExecute", "RemoveIPC"),
		lists(o("Service", Paths, "ReadWritePaths", "ReadOnlyPaths", "InaccessiblePaths")),
		lists(o("Service", Exits, "SuccessExitStatus", "RestartPreventExitStatus", "RestartForceExitStatus")),
		lists(o("Service", Program, "ExecStart", "ExecStartPre", "ExecStartPost", "ExecReload", "ExecStop", "ExecStopPost")),
		shown(lists(o("Service", Free, "ExecCondition", "EnvironmentFile", "PassEnvironment", "UnsetEnvironment", "SupplementaryGroups", "CapabilityBoundingSet", "AmbientCapabilities", "RestrictAddressFamilies", "SystemCallFilter", "SystemCallArchitectures",
			"BindPaths", "BindReadOnlyPaths", "LoadCredential", "SetCredential", "DeviceAllow", "IPAddressAllow", "IPAddressDeny", "TemporaryFileSystem", "Sockets", "RuntimeDirectory", "StateDirectory", "CacheDirectory", "LogsDirectory", "ConfigurationDirectory"))),
		shown(o("Service", Free, "Group", "DynamicUser", "PIDFile", "BusName", "Slice", "Delegate", "StandardInput", "SyslogIdentifier", "SyslogLevel", "RootDirectory", "LimitCORE", "LimitMEMLOCK", "TTYPath", "PAMName", "RuntimeDirectoryMode", "RuntimeDirectoryPreserve",
			"ReloadSignal", "FinalKillSignal", "IgnoreSIGPIPE", "TimeoutAbortSec", "TimeoutStartFailureMode", "MemoryAccounting", "CPUAccounting", "TasksAccounting", "DevicePolicy", "SystemCallErrorNumber", "KeyringMode", "ProcSubset", "UtmpIdentifier", "IOSchedulingClass", "CPUSchedulingPolicy", "FileDescriptorStoreMax", "RestrictFileSystems")),

		lists(o("Timer", Trigger, "OnCalendar", "OnActiveSec", "OnBootSec", "OnStartupSec", "OnUnitActiveSec", "OnUnitInactiveSec")),
		o("Timer", Bool, "Persistent", "WakeSystem", "RemainAfterElapse", "FixedRandomDelay"),
		o("Timer", Duration, "AccuracySec", "RandomizedDelaySec"),
		shown(o("Timer", Units, "Unit")),
		shown(lists(o("Install", Units, "WantedBy", "RequiredBy", "Also", "Alias"))), shown(o("Install", Free, "DefaultInstance")),
	)
}()

// Table lists what may stand in an addition, for the completion of the editor.
func Table(section string) []Known {
	out := []Known{}
	for _, k := range table {
		if k.Offered && (k.Section == section || k.Section == "Unit") {
			out = append(out, k)
		}
	}
	return out
}

// Find looks a setting up, also by its older name.
func Find(section, key string) *Known {
	if a := aliases[key]; a != "" {
		key = a
	}
	if section != "Unit" && section != "Install" && section != "Timer" {
		section = "Service"
	}
	for i := range table {
		if table[i].Section == section && table[i].Key == key {
			return &table[i]
		}
	}
	return nil
}

var (
	durationForm = regexp.MustCompile(`^(\d+(\.\d+)?\s*(us|usec|ms|msec|s|sec|second|seconds|m|min|minute|minutes|h|hr|hour|hours|d|day|days|w|week|weeks|month|months|y|year|years)?\s*)+$`)
	sizeForm     = regexp.MustCompile(`^(\d+(\.\d+)?[KMGT]?|\d{1,3}(\.\d+)?%)$`)
	nameForm     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	unitForm     = regexp.MustCompile(`^[A-Za-z0-9:_.\\@-]+\.(service|socket|target|timer|path|mount|slice|device)$`)
	partForm     = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*([a-z]*)`)
)

// Seconds reads a duration. ok is false for "infinity" and for nonsense.
func Seconds(s string) (d time.Duration, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" || !durationForm.MatchString(s) {
		return 0, false
	}
	units := map[string]time.Duration{"us": time.Microsecond, "usec": time.Microsecond, "ms": time.Millisecond, "msec": time.Millisecond, "": time.Second, "s": time.Second, "sec": time.Second, "second": time.Second, "seconds": time.Second,
		"m": time.Minute, "min": time.Minute, "minute": time.Minute, "minutes": time.Minute, "h": time.Hour, "hr": time.Hour, "hour": time.Hour, "hours": time.Hour, "d": 24 * time.Hour, "day": 24 * time.Hour, "days": 24 * time.Hour,
		"w": 7 * 24 * time.Hour, "week": 7 * 24 * time.Hour, "weeks": 7 * 24 * time.Hour, "month": 2629800 * time.Second, "months": 2629800 * time.Second, "y": 31557600 * time.Second, "year": 31557600 * time.Second, "years": 31557600 * time.Second}
	for _, m := range partForm.FindAllStringSubmatch(s, -1) {
		n, err := strconv.ParseFloat(m[1], 64)
		x := n * float64(units[m[2]])
		if err != nil || x+float64(d) > float64(1<<62) {
			return 0, false
		}
		d += time.Duration(x)
	}
	return d, true
}

var bools = []string{"yes", "no", "true", "false", "on", "off", "1", "0"}

// IsTrue reads a yes.
func IsTrue(s string) bool {
	return slices.Contains([]string{"yes", "true", "on", "1"}, strings.ToLower(s))
}

// Fits says why a value cannot be used, with what is allowed.
func (k *Known) Fits(v string) (word, allowed string, ok bool) {
	bad := func(w, a string) (string, string, bool) { return w, a, false }
	if v == "" {
		return "", "", true // clears it, or takes the usual value
	}
	whole := func(lo, hi int, v, more string) (string, string, bool) {
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			return bad(v, "A number from "+strconv.Itoa(lo)+" to "+strconv.Itoa(hi)+more+".")
		}
		return "", "", true
	}
	switch k.Kind {
	case Choice:
		vals := k.Values
		if !slices.Contains(vals, v) && !((k.Key == "ProtectSystem" || k.Key == "ProtectHome") && slices.Contains(bools, v)) {
			return bad(v, strings.Join(vals, ", ")+".")
		}
	case Bool:
		if !slices.Contains(bools, strings.ToLower(v)) {
			return bad(v, "yes or no.")
		}
	case Duration:
		if _, ok := Seconds(v); !ok && v != "infinity" {
			return bad(v, "A time such as 30s, 5min or 1h.")
		}
	case Size:
		if !sizeForm.MatchString(v) && v != "infinity" {
			return bad(v, "A size such as 512M or 2G, a share such as 40%, or infinity.")
		}
	case Number:
		if v == "infinity" && (strings.HasPrefix(k.Key, "Limit") || k.Key == "TasksMax") {
			break
		}
		if k.Key == "LimitNOFILE" || k.Key == "LimitNPROC" {
			if a, b, both := strings.Cut(v, ":"); both {
				if w, l, ok := whole(k.Min, k.Max, a, ""); !ok {
					return bad(w, l)
				}
				v = b
			}
		}
		return whole(k.Min, k.Max, v, "")
	case "percent":
		n, isShare := strings.CutSuffix(v, "%")
		if !isShare {
			return bad(v, "A share such as 50%. 100% is one whole processor.")
		}
		return whole(k.Min, k.Max, n, " with a percent sign")
	case "mode":
		if n, err := strconv.ParseUint(v, 8, 32); err != nil || n > 0o777 {
			return bad(v, "A number such as 0027.")
		}
	case Exits:
		for _, x := range strings.Fields(v) {
			if n, err := strconv.Atoi(x); (err != nil || n < 0 || n > 255) && !strings.HasPrefix(x, "SIG") {
				return bad(x, "Numbers from 0 to 255, or signals such as SIGTERM.")
			}
		}
	case Units:
		for _, x := range strings.Fields(v) {
			if !unitForm.MatchString(x) {
				return bad(x, "Names with their ending, such as postgresql.service.")
			}
		}
	case Paths:
		l, closed := Words(v)
		if !closed {
			return bad(cut(v), "Both quotation marks, and a backslash only before a quotation mark or another backslash.")
		}
		for _, x := range l {
			if k.Key == "WorkingDirectory" && (x == "~" || x == "-~") {
				continue
			}
			p := strings.TrimLeft(x, "-+!|")
			if !strings.HasPrefix(p, "/") || strings.Contains(p+"/", "/../") {
				return bad(x, "A complete path that begins with a slash.")
			}
		}
	case Variable:
		l, closed := Words(v)
		if !closed {
			return bad(cut(v), "Both quotation marks, and a backslash only before a quotation mark or another backslash.")
		}
		for _, x := range l {
			if n, _, has := strings.Cut(x, "="); !has || !nameForm.MatchString(n) {
				return bad(cut(n), "NAME=value. Put it into quotation marks if it contains spaces.")
			}
		}
	case Program:
		l, closed := Words(v)
		if !closed {
			return bad(cut(v), "Both quotation marks, and a backslash only before a quotation mark or another backslash.")
		}
		if p := strings.TrimLeft(l[0], "-@:"); !strings.HasPrefix(p, "/") || strings.Contains(p+"/", "/../") {
			return bad(l[0], "The complete path of a program, such as /usr/bin/node, and its values.")
		}
	case Trigger:
		if k.Key == "OnCalendar" {
			if _, err := ParseCalendar(v); err != nil {
				return bad(v, "A time such as *-*-* 03:00:00 or Mon..Fri 08:30.")
			}
		} else if _, ok := Seconds(v); !ok {
			return bad(v, "A time such as 15min.")
		}
	}
	return "", "", true
}

// Rules are what an addition may do besides the form of its lines.
type Rules struct {
	Section string // Service or Timer
	// Root: the service has full rights, so its programs, the variables that
	// make a program load others, and its account are not changed by NOVA.
	Root bool
	// Account tells whether an account may be used.
	Account func(name string) bool
}

// Loaders are variables by which a program is made to run others.
func Loaders(name string) bool {
	return strings.HasPrefix(name, "LD_") || strings.HasPrefix(name, "GCONV_") || slices.Contains([]string{"PATH", "BASH_ENV", "ENV", "SHELL", "IFS", "PYTHONPATH", "PYTHONHOME", "PYTHONSTARTUP", "PERL5LIB", "PERL5OPT", "PERLLIB", "RUBYLIB", "RUBYOPT", "GEM_PATH", "GEM_HOME",
		"NODE_OPTIONS", "NODE_PATH", "JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS", "CLASSPATH", "GIT_SSH", "GIT_SSH_COMMAND", "GIT_EXEC_PATH", "EDITOR", "PAGER", "OPENSSL_CONF", "OPENSSL_MODULES", "PHPRC", "PHP_INI_SCAN_DIR", "LUA_PATH", "LUA_CPATH", "MALLOC_CONF", "GLIBC_TUNABLES"}, name)
}

// Check examines a whole addition and returns the first line that cannot be
// used.
func Check(text string, r Rules) ([]Line, *Problem) {
	l, p := Parse(text)
	if p != nil {
		return nil, p
	}
	// Nobody should have to guess where a line ends.
	for i, row := range strings.Split(text, "\n") {
		if strings.HasSuffix(trim(row), `\`) {
			return nil, &Problem{i + 1, `\`, "A line cannot go on in the next one here.", "Write it in one line."}
		}
	}
	const sudo = "Whoever has sudo can do this in a terminal: sudo systemctl edit"
	for _, x := range l {
		if x.Section != "Unit" && x.Section != r.Section {
			return nil, &Problem{x.N, x.Section, quoted("["+cut(x.Section)+"]") + " is not used here.", "[Unit] or [" + r.Section + "]."}
		}
		k := Find(x.Section, x.Key)
		if k == nil {
			return nil, &Problem{x.N, x.Key, quoted(cut(x.Key)) + " is not a known setting in this section.", near(r.Section, x.Section, x.Key)}
		}
		if !k.Offered {
			return nil, &Problem{x.N, x.Key, quoted(x.Key) + " is not changed by NOVA.", sudo}
		}
		if w, allowed, ok := k.Fits(x.Value); !ok {
			return nil, &Problem{x.N, w, quoted(cut(w)) + " is not allowed here.", allowed}
		}
		switch k.Kind {
		case Program:
			if r.Root {
				return nil, &Problem{x.N, x.Key, "What a service with full rights starts is not changed by NOVA.", sudo}
			}
		case Account:
			if r.Root {
				return nil, &Problem{x.N, x.Key, "The account of a service with full rights is not changed by NOVA.", sudo}
			}
			if r.Account != nil && !r.Account(x.Value) {
				return nil, &Problem{x.N, x.Value, quoted(cut(x.Value)) + " is not allowed here.", "An existing account of a person, never root."}
			}
		case Variable:
			w, _ := Words(x.Value)
			for _, v := range w {
				if n, _, _ := strings.Cut(v, "="); r.Root && Loaders(n) {
					return nil, &Problem{x.N, n, quoted(n) + " is not set by NOVA for a service with full rights.", sudo}
				}
			}
		}
	}
	return l, nil
}

// near names settings that resemble a misspelt one.
func near(section, in, key string) string {
	best, at := "", 4
	for _, k := range Table(section) {
		if k.Section != in {
			continue
		}
		if d := distance(strings.ToLower(k.Key), strings.ToLower(key)); d < at {
			best, at = k.Key, d
		}
	}
	if best != "" {
		return "Perhaps " + best + "."
	}
	return "Choose one from the list."
}

func distance(a, b string) int {
	if len(a) > 64 || len(b) > 64 {
		return 99
	}
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		prev := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			c := prev
			if a[i-1] != b[j-1] {
				c = 1 + min(prev, row[j], row[j-1])
			}
			prev, row[j] = row[j], c
		}
	}
	return row[len(b)]
}

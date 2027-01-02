package alr

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
)

const (
	Notice   = "notice"
	Warning  = "warning"
	Critical = "critical"
)

func severityRank(s string) int { return map[string]int{Notice: 1, Warning: 2, Critical: 3}[s] }

// Strictness of the standard rules.
const (
	Calm   = "calm"
	Normal = "normal"
	Strict = "strict"
)

// Rule is one of the standard rules (chapter 7.5) as this version can check
// it. A rule whose values nobody supplies is not shown at all.
type Rule struct {
	ID       string
	Name     string
	Module   string
	Severity string
	First    string // the first step

	// Threshold and After for calm, normal and strict.
	Threshold [3]float64
	After     [3]time.Duration
	Unit      string // percent, or empty for rules without a threshold
	Min, Max  float64
	// Margin below the threshold in which an alert stays, so that a value at
	// the limit does not ring again and again.
	Margin float64
	// Life ends alerts about a single moment that nobody can take back.
	Life time.Duration
	// Under names a rule that covers this one for the same object.
	Under string
	// Grave is the value from which on the alert is critical, whatever Severity
	// says. 0: never.
	Grave float64
	// Needs names the module without which the rule could never fire.
	Needs string
	// Both: what events tell counts beside what a source says, because two
	// modules know about it.
	Both bool
	// Sourced rules are only shown when somebody has promised to judge them.
	Sourced bool
	// Own is set for the rules that people have written (ALR-02).
	Own *Own

	Title func(o core.Object, v float64) string
}

const (
	diskWill   = "disk-will-be-full"
	diskFull   = "disk-almost-full"
	diskFiles  = "room-for-files-running-out"
	memPress   = "memory-pressure"
	stopped    = "program-stopped-by-the-system"
	cpuBusy    = "processor-busy-without-a-break"
	svcFailed  = "service-failed"
	unhealthy  = "container-unhealthy"
	restarting = "container-restarts-in-a-loop"
	attack     = "sustained-attack-on-the-sign-in"
	urgent     = "urgent-security-update"
	auditFails = "audit-log-cannot-be-written"
	channelBad = "channel-fails"
	bkpMissing = "backup-missing"
	bkpTest    = "restore-test-failed"
	bkpUnusual = "backup-unusual"
	certEnds   = "certificate-ends-soon"
	burst      = "burst-allowance-nearly-used-up"
	noAnswer   = "address-does-not-answer"
	release    = "release-failed-or-was-taken-back"
	oddSignIn  = "unusual-sign-in"
	openDoor   = "door-open-to-the-internet"
	fileEdited = "important-file-changed"
	silent     = "sign-of-life-missing"
	schedule   = "schedule-failed-or-did-not-run"
	secretEnds = "secret-or-token-ends-soon"
	restartDue = "restart-is-overdue"
	nearLimit  = "container-near-its-limit"
)

func same3[T any](v T) [3]T { return [3]T{v, v, v} }

func percent(v float64) string { return fmt.Sprintf("%.0f percent", v) }

func named(o core.Object, fallback string) string {
	if o.Name == "" {
		return fallback
	}
	return `"` + strings.TrimSuffix(o.Name, ".service") + `"`
}

var rules = func() []*Rule {
	m := time.Minute
	l := []*Rule{
		{ID: diskFull, Threshold: [3]float64{97, 95, 90}, After: same3(m), Unit: "percent", Min: 50, Max: 99, Margin: 2, Needs: "MON",
			Title: func(o core.Object, v float64) string {
				return fmt.Sprintf("The disk %s is %s full.", named(o, "of the server"), percent(v))
			}},
		{ID: diskWill, Threshold: [3]float64{90, 80, 70}, After: [3]time.Duration{3 * time.Hour, time.Hour, 30 * m}, Unit: "percent", Min: 50, Max: 95, Margin: 2, Under: diskFull, Needs: "MON",
			Title: func(o core.Object, v float64) string {
				return fmt.Sprintf("The disk %s will be full. It is at %s now.", named(o, "of the server"), percent(v))
			}},
		{ID: diskFiles, Threshold: [3]float64{95, 90, 80}, After: same3(10 * m), Unit: "percent", Min: 50, Max: 99, Margin: 2, Needs: "MON",
			Title: func(o core.Object, v float64) string {
				return fmt.Sprintf("The disk %s has little room for more files: %s of the possible number are used.", named(o, "of the server"), percent(v))
			}},
		{ID: memPress, Threshold: [3]float64{20, 10, 5}, After: [3]time.Duration{10 * m, 5 * m, 3 * m}, Unit: "percent", Min: 1, Max: 90, Margin: 3, Needs: "MON",
			Title: func(_ core.Object, v float64) string {
				return fmt.Sprintf("Programs wait for memory in %s of the time.", percent(v))
			}},
		{ID: stopped, Life: time.Hour, Needs: "MON",
			Title: func(o core.Object, _ float64) string {
				if o.Kind == "server" {
					return "The system stopped a program, because memory was used up."
				}
				return fmt.Sprintf("The system stopped a program of %s, because memory was used up.", named(o, "the server"))
			}},
		{ID: cpuBusy, Threshold: [3]float64{98, 95, 90}, After: [3]time.Duration{30 * m, 15 * m, 10 * m}, Unit: "percent", Min: 50, Max: 100, Margin: 5, Needs: "MON",
			Title: func(_ core.Object, v float64) string {
				return fmt.Sprintf("The processor has been busy without a break: %s, which is unusual for this hour.", percent(v))
			}},
		{ID: svcFailed, After: [3]time.Duration{3 * m, m, 30 * time.Second}, Needs: "SVC",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("The service %s has failed.", named(o, "on this server"))
			}},
		{ID: unhealthy, After: [3]time.Duration{5 * m, 2 * m, m}, Needs: "CTR",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("The container %s does not pass its health check.", named(o, "on this server"))
			}},
		{ID: restarting, Threshold: [3]float64{5, 3, 3}, Unit: "crashes", Min: 2, Max: 20, Life: 15 * m, Needs: "CTR",
			Title: func(o core.Object, v float64) string {
				return fmt.Sprintf("The container %s crashed %.0f times within ten minutes.", named(o, "on this server"), v)
			}},
		// CTR-09 asks for it; the list of chapter 7.5 does not name it.
		{ID: nearLimit, Name: "Container near its limit", Module: "CTR", Severity: Warning, First: "Raise the limit, or look for what uses so much",
			Threshold: [3]float64{95, 90, 80}, After: [3]time.Duration{10 * m, 5 * m, 2 * m}, Unit: "percent", Min: 50, Max: 99, Margin: 5, Needs: "MON", Sourced: true,
			Title: func(o core.Object, v float64) string {
				return fmt.Sprintf("The container %s uses %s of the memory that it may have.", named(o, "on this server"), percent(v))
			}},
		{ID: attack, Life: time.Hour, Needs: "IAM",
			Title: func(core.Object, float64) string {
				return "Somebody tries to guess passwords from several networks."
			}},
		{ID: urgent, Needs: "UPD", Both: true,
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("An urgent security update is waiting: %s.", named(o, "NOVA"))
			}},
		{ID: auditFails, Life: 30 * m,
			Title: func(core.Object, float64) string { return "The audit log cannot be written." }},
		{ID: bkpMissing, Needs: "BKP",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("The backup %s is missing.", named(o, "of this server"))
			}},
		{ID: bkpTest, Needs: "BKP",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("The restore test of the backup %s failed.", named(o, "of this server"))
			}},
		{ID: bkpUnusual, Name: "Backup is unusual", Module: "BKP", Severity: Critical, First: "Look at what has changed before you remove anything", Needs: "BKP",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("The last backup %s is very different from the ones before.", named(o, "of this server"))
			}},
		// The value is the used part of the lifetime in percent. DOM reports it
		// only after two thirds and a failed attempt.
		{ID: certEnds, Grave: 75, Needs: "DOM",
			Title: func(o core.Object, v float64) string {
				if v >= 100 {
					return fmt.Sprintf("The certificate of %s has ended.", named(o, "an address"))
				}
				return fmt.Sprintf("The certificate of %s ends soon, and it could not be renewed.", named(o, "an address"))
			}},
		{ID: burst, Needs: "MON", Sourced: true,
			Title: func(o core.Object, _ float64) string {
				return "The allowance of this machine is nearly used up. Then the provider slows it down."
			}},
		{ID: noAnswer, Needs: "MON", Sourced: true,
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("The address %s does not answer.", named(o, "of a check"))
			}},
		{ID: release, Life: closes, Needs: "DEP",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("The last release of %s did not succeed.", named(o, "an application"))
			}},
		{ID: oddSignIn, Life: closes, Needs: "SEC",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("An unusual sign-in: %s.", named(o, "an account"))
			}},
		{ID: openDoor, Life: closes, Needs: "SEC", Both: true,
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("Everybody on the internet can reach %s.", named(o, "a service that should be closed"))
			}},
		{ID: fileEdited, Life: closes, Needs: "SEC",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("The important file %s was changed without a known reason.", named(o, "of the system"))
			}},
		{ID: silent, Title: func(core.Object, float64) string {
			return "The signs of life of this server do not reach the other place."
		}},
		{ID: schedule, Needs: "AUT",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("The schedule %s failed or did not run.", named(o, "of this server"))
			}},
		{ID: secretEnds, Life: 8 * closes, Needs: "SCR",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("%s ends soon.", named(o, "A secret"))
			}},
		{ID: restartDue, Needs: "PKG", Sourced: true,
			Title: func(core.Object, float64) string {
				return "This server has needed a restart for more than 14 days."
			}},
		{ID: channelBad, Name: "Channel does not work", Module: "ALR", Severity: Critical, First: "Look at the reason and send a test message",
			Title: func(o core.Object, _ float64) string {
				return fmt.Sprintf("Alerts no longer arrive on the channel %s.", named(o, "outside"))
			}},
	}
	for _, r := range l {
		for _, c := range catalog.AlertRules {
			if c.ID == r.ID {
				r.Name, r.Module, r.Severity, r.First = c.Name, c.Module, c.Severity, c.First
				// "warning, critical in the last quarter": Grave knows the rest.
				r.Severity, _, _ = strings.Cut(r.Severity, ",")
			}
		}
		if r.Name == "" {
			panic("alr: the rule " + r.ID + " is not in the catalogue")
		}
	}
	return l
}()

func (r *Rule) severity(v float64) string {
	if r.Grave > 0 && v >= r.Grave {
		return Critical
	}
	return r.Severity
}

var standard = func() map[string]*Rule {
	out := make(map[string]*Rule, len(rules))
	for _, r := range rules {
		out[r.ID] = r
	}
	return out
}()

// ruleByID finds a standard rule.
func ruleByID(id string) *Rule { return standard[id] }

// rule finds a standard or an own rule. The lock is held.
func (m *Module) rule(id string) *Rule {
	if r := standard[id]; r != nil {
		return r
	}
	return m.own[id]
}

// limits of a rule under a strictness and the wishes of a person.
type limits struct {
	on        bool
	threshold float64
	after     time.Duration
}

func setIndex(set string) int {
	switch set {
	case Calm:
		return 0
	case Strict:
		return 2
	}
	return 1
}

func (r *Rule) limits(set string, o override) limits {
	i := setIndex(set)
	l := limits{on: true, threshold: r.Threshold[i], after: r.After[i]}
	if o.off {
		l.on = false
	}
	if o.threshold > 0 {
		l.threshold = math.Min(math.Max(o.threshold, r.Min), r.Max)
	}
	return l
}

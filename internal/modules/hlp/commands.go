package hlp

import (
	"fmt"
	"strconv"
	"strings"
)

// What one would have typed. Only commands that do the same belong here; what
// NOVA adds stands in differ. The test compares every field that is read with
// the real input of the action.
var commands = map[string]func(*builder){
	// Files: with the rights of the person, never with sudo.
	"files.create": func(b *builder) {
		p := b.or("NAME", join(b.str("folder"), b.str("name")))
		if b.str("kind") == "folder" {
			b.run(false, "mkdir # makes a folder", "--", p)
			return
		}
		b.run(false, "touch # makes an empty file", "--", p)
		if b.str("template") != "" {
			b.differ("NOVA also writes the text of the template into the file.")
		}
		b.differ("NOVA refuses if the name is taken; touch would only change the time of the file.")
	},
	"files.rename": func(b *builder) {
		from, to := b.list("items", "from"), b.list("items", "to")
		for i := range min(len(from), len(to), mostWords) {
			b.run(false, "mv # renames", "-n # never replaces a file", "--", b.w(join(b.str("folder"), from[i]), "the old name"), b.w(join(b.str("folder"), to[i]), "the new name"))
		}
		if b.str("pattern") != "" {
			b.differ("The new names come from a pattern. NOVA checks all of them before it renames the first one.")
		}
		b.differ("NOVA remembers the old names, so the renaming can be undone.")
	},
	"files.transfer": func(b *builder) {
		to := b.names("the target folder", "TARGET", some(b.str("to"))...)
		what := b.names("what is taken", "FILE", b.list("paths", "")...)
		if b.yes("move") {
			b.run(false, "mv # moves", replace(b.str("conflict")), "--", what, to)
		} else {
			b.run(false, "cp # copies", "--archive # with folders, times and rights", replace(b.str("conflict")), "--", what, to)
		}
		b.differ("NOVA shows the progress, can be stopped, and goes on after an interruption.")
		if b.yes("verify") {
			b.differ("NOVA also reads every copy again and compares it.")
		}
	},
	"files.trash": func(b *builder) {
		b.run(false, "rm # deletes at once", "--recursive # folders with everything in them", "--", b.names("what is removed", "FILE", b.list("paths", "")...))
		b.differ("rm has no way back. NOVA moves the files into its trash instead, from where they can be restored.")
	},
	"files.delete": func(b *builder) {
		b.run(false, "rm # deletes at once", "--recursive # folders with everything in them", "--", b.names("what is removed", "FILE", b.list("paths", "")...))
	},
	"files.rights":        func(b *builder) { rights(b, false) },
	"files.rights.raised": func(b *builder) { rights(b, true) },
	"files.compress": func(b *builder) {
		to := b.or("ARCHIVE", join(b.str("to"), b.str("name")))
		what := b.names("what goes into it", "FILE", b.list("paths", "")...)
		if b.str("format") == "zip" {
			b.run(false, "zip # makes a zip archive", "-r # with folders", to, what)
		} else {
			b.run(false, "tar # packs files", "--create", "--auto-compress # the ending of the name decides", "--file", to, "--", what)
		}
		if len(b.list("leaveOut", "")) > 0 {
			b.differ("NOVA leaves out the folders that were named.")
		}
	},
	"files.extract": func(b *builder) {
		from := b.or("ARCHIVE", b.str("path"))
		to := b.names("the target folder", "TARGET", some(b.str("to"))...)
		if strings.HasSuffix(strings.ToLower(b.str("path")), ".zip") {
			b.run(false, "unzip", from, "-d # into this folder", to)
		} else {
			b.run(false, "tar", "--extract", "--file", from, "--directory # into this folder", to)
		}
		b.differ("NOVA refuses names that lead out of the folder, and stops when the content grows over the limit.")
	},

	// Services.
	"services.start":   func(b *builder) { control(b, "start # starts it now") },
	"services.stop":    func(b *builder) { control(b, "stop # ends it now") },
	"services.restart": func(b *builder) { control(b, "restart # ends it and starts it again") },
	"services.reload":  func(b *builder) { control(b, "reload # reads its settings again without an interruption") },
	"services.start-mode": func(b *builder) {
		unit := b.or("UNIT", b.str("unit"))
		switch b.str("mode") {
		case "server":
			b.run(true, "systemctl", "enable # starts together with the server", unit)
		case "never":
			b.run(true, "systemctl", "mask # nothing can start it", unit)
		default:
			b.run(true, "systemctl", "disable # no longer starts together with the server", unit)
		}
	},
	"services.load": func(b *builder) { b.run(true, "systemctl", "daemon-reload # reads all definitions again") },
	"services.restart-vital": func(b *builder) {
		verb := "restart"
		if b.str("action") == "reload" {
			verb = "reload"
		}
		b.run(true, "systemctl", verb, b.or("UNIT", b.str("unit")))
		b.differ("The bare command has no safety timer. NOVA goes back by itself if nobody confirms in time.")
	},
	"services.timers.pause": func(b *builder) {
		verb := "disable # no further runs, also after a restart of the server"
		if b.yes("on") {
			verb = "enable"
		}
		b.run(true, "systemctl", verb, "--now # not only from the next start on", b.or("TIMER", b.str("unit")))
	},
	"packages.renew": func(b *builder) {
		b.run(true, "systemctl", "restart", b.names("the services", "UNIT", b.list("units", "")...))
		b.differ("NOVA restarts one after another and stops at the first one that does not come back.")
	},
	"server.power.set": func(b *builder) {
		if b.str("action") == "off" {
			b.run(true, "systemctl", "poweroff # ends everything and switches off")
		} else {
			b.run(true, "systemctl", "reboot # ends everything and starts again")
		}
		b.differ("NOVA tells everybody who is signed in, and can wait for a time or for running work.")
	},

	// Programs.
	"mon.program.end": func(b *builder) {
		sig := map[string]string{"force": "-KILL # ends it at once, unsaved work is lost", "pause": "-STOP # holds it until it gets CONT"}[b.str("how")]
		if sig == "" {
			sig = "-TERM # asks it to end"
		}
		b.run(false, "kill", sig, b.id("id", "PID"))
		b.differ("NOVA makes sure that the number still belongs to the same program. Programs of other accounts need sudo.")
	},
	"mon.program.priority": func(b *builder) {
		switch b.str("how") {
		case "continue":
			b.run(false, "kill", "-CONT # lets it go on", b.id("id", "PID"))
		case "normal":
			b.run(true, "renice # changes the priority", "--priority", "0", "--pid", b.id("id", "PID"))
			b.differ("Only root may raise a priority again.")
		default:
			b.run(false, "renice # changes the priority", "--priority", "10 # higher numbers wait for the others", "--pid", b.id("id", "PID"))
		}
	},
	"disks.hold": func(b *builder) {
		sig := "-CONT # lets it go on"
		if b.yes("hold") {
			sig = "-STOP # holds it until it gets CONT"
		}
		b.run(false, "kill", sig, b.id("pid", "PID"))
	},

	// Packages. The plan was calculated before, so only its name is known here.
	"packages.refresh": func(b *builder) {
		b.run(true, "apt-get", "update # asks the sources for new versions")
		dnf(b, "dnf makecache")
	},
	"packages.install": func(b *builder) {
		b.run(true, "apt-get", "install", "--no-install-recommends # only what is needed", b.packages())
		dnf(b, "dnf install")
		b.differ("NOVA installs exactly the plan that was shown, and does not start new services by itself.")
	},
	"packages.remove": func(b *builder) {
		b.run(true, "apt-get", "remove # settings files stay", b.packages())
		dnf(b, "dnf remove")
		b.differ("NOVA refuses packages that the system needs.")
	},
	"packages.update": func(b *builder) {
		b.run(true, "apt-get", "install", "--only-upgrade # nothing new is added", b.packages())
		dnf(b, "dnf upgrade")
		b.differ("The update goes on without NOVA if the connection breaks, and changed settings files stay.")
	},
	"packages.finish": func(b *builder) {
		b.run(true, "dpkg", "--configure", "-a # completes what was interrupted")
		b.run(true, "apt-get", "install", "--fix-broken # adds what is missing")
	},

	// Disks.
	"disks.unmount": func(b *builder) {
		b.run(true, "umount # takes the disk out of the tree of folders", b.or("PLACE", b.str("place")))
		b.differ("NOVA also takes out the line in /etc/fstab, so the disk does not come back at the next start.")
	},
	"disks.mount": func(b *builder) {
		b.run(true, "mkdir", "-p", b.names("the folder", "PLACE", some(b.str("place"))...))
		b.run(true, "mount", b.w("/dev/"+orText(b.str("device"), "DEVICE"), "the disk"), b.names("the folder", "PLACE", some(b.str("place"))...))
		b.differ("NOVA also writes a line with “nofail” into /etc/fstab and tests it before it counts.")
	},
	"disks.swap": func(b *builder) {
		n, _ := b.num("size")
		if n == 0 {
			b.run(true, "swapoff", "SWAPFILE")
			b.run(true, "rm", "SWAPFILE")
			b.blanks = true
			return
		}
		b.run(true, "fallocate # reserves the space", "--length", strconv.FormatInt(int64(n), 10), "/swapfile")
		b.run(true, "chmod", "600 # only root may read it", "/swapfile")
		b.run(true, "mkswap", "/swapfile")
		b.run(true, "swapon", "/swapfile")
		b.differ("NOVA uses a file of its own in another place, and writes it into /etc/fstab.")
	},

	// Containers.
	"containers.start":   func(b *builder) { containers(b, "start") },
	"containers.stop":    func(b *builder) { containers(b, "stop # asks it to end, then ends it") },
	"containers.restart": func(b *builder) { containers(b, "restart") },
	"containers.pause":   func(b *builder) { containers(b, "pause # holds all its programs") },
	"containers.unpause": func(b *builder) { containers(b, "unpause") },
	"containers.remove": func(b *builder) {
		e, names := b.targets()
		force := ""
		if b.yes("stop") {
			force = "--force # also if it runs"
		}
		b.run(false, e, "rm", force, names)
		if v := b.list("volumes", ""); len(v) > 0 {
			b.run(false, e, "volume", "rm", b.names("its volumes", "VOLUME", v...))
		}
		b.docker()
	},
	"containers.limits": func(b *builder) {
		w := []any{b.engine(), "update # changes limits while it runs"}
		if n, ok := b.num("memory"); ok && n > 0 {
			w = append(w, "--memory", strconv.FormatInt(int64(n), 10))
		}
		if n, ok := b.num("cpus"); ok && n > 0 {
			w = append(w, "--cpus", strconv.FormatFloat(n, 'f', -1, 64))
		}
		b.run(false, append(w, b.or("CONTAINER", b.str("name"), b.str("id")))...)
		b.differ("NOVA remembers the limits from before, so they can be put back.")
		b.docker()
	},
	"images.pull": func(b *builder) {
		b.run(false, b.engine(), "pull # fetches it from its registry", b.or("IMAGE", b.str("image")))
		b.docker()
	},
	"images.push": func(b *builder) {
		b.run(false, b.engine(), "tag", b.or("IMAGE", b.str("name"), b.str("id")), b.names("the new name", "TARGET", some(b.str("to"))...))
		b.run(false, b.engine(), "push", b.names("sends it to its registry", "TARGET", some(b.str("to"))...))
		b.docker()
	},
	"images.remove": func(b *builder) {
		l := b.list("names", "")
		if len(l) == 0 {
			l = some(orText(b.str("name"), b.str("id")))
		}
		b.run(false, b.engine(), "rmi", b.names("the image", "IMAGE", l...))
		b.docker()
	},
	"volumes.create": func(b *builder) {
		b.run(false, b.engine(), "volume", "create", b.or("VOLUME", b.str("name")))
		b.docker()
	},
	"volumes.remove": func(b *builder) {
		b.run(false, b.engine(), "volume", "rm # with everything in it", b.or("VOLUME", b.str("name")))
		b.docker()
	},
	"networks.create": func(b *builder) {
		w := []any{b.engine(), "network", "create"}
		if b.yes("internal") {
			w = append(w, "--internal # without a way to the internet")
		}
		if r := b.str("range"); r != "" {
			w = append(w, "--subnet", b.w(r, ""))
		}
		b.run(false, append(w, b.or("NETWORK", b.str("name")))...)
		b.docker()
	},
	"networks.join": func(b *builder) {
		w := []any{b.engine(), "network", "connect"}
		for _, a := range b.list("aliases", "") {
			w = append(w, "--alias", b.w(a, "another name for it"))
		}
		b.run(false, append(w, b.or("NETWORK", b.str("name")), b.names("the container", "CONTAINER", some(b.str("container.name"))...))...)
		b.docker()
	},
	"networks.leave": func(b *builder) {
		b.run(false, b.engine(), "network", "disconnect", b.or("NETWORK", b.str("name")), b.names("the container", "CONTAINER", some(b.str("container.name"))...))
		b.docker()
	},
	"networks.remove": func(b *builder) {
		b.run(false, b.engine(), "network", "rm", b.or("NETWORK", b.str("name")))
		b.docker()
	},

	// Git. Without a folder the line is meant for the folder of the project.
	"git.clone": func(b *builder) {
		w := []any{"git", "clone"}
		if b.yes("latest") {
			w = append(w, "--depth=1 # only the newest state")
		}
		w = append(w, "--", b.or("ADDRESS", b.str("address")))
		if p := join(b.str("parent"), b.str("name")); b.str("name") != "" {
			w = append(w, b.w(p, "the new folder"))
		}
		b.run(false, w...)
	},
	"git.init":  func(b *builder) { b.git("init") },
	"git.fetch": func(b *builder) { b.git("fetch # fetches, and changes none of your files") },
	"git.receive": func(b *builder) {
		how := "--no-rebase # combines both histories"
		if b.yes("onTop") {
			how = "--rebase # puts your commits on top"
		}
		b.git("pull", how)
		b.differ("NOVA keeps a point to return to before it changes files.")
	},
	"git.send": func(b *builder) {
		b.git("push")
		b.differ("NOVA never overwrites what others have sent, and looks for secrets before it sends.")
	},
	"git.commit": func(b *builder) {
		if l := b.list("files", "path"); b.yes("all") || len(l) == 0 {
			b.git("add", "--all")
		} else {
			b.git("add", "--", b.names("these files", "FILE", l...))
		}
		w := []any{"commit"}
		if b.yes("amend") {
			w = append(w, "--amend # replaces the last commit")
		}
		if b.yes("skipChecks") {
			w = append(w, "--no-verify # without the checks of the project")
		}
		b.git(append(w, "--message", b.names("the message", "MESSAGE", some(b.str("message"))...))...)
		b.differ("NOVA looks for secrets and very large files first. Single lines can be chosen with “git add --patch”.")
	},
	"git.branches.switch": func(b *builder) {
		if b.yes("new") {
			w := []any{"switch", "--create # a new branch", b.or("BRANCH", b.str("branch"))}
			if f := b.str("from"); f != "" {
				w = append(w, b.w(f, "where it begins"))
			}
			b.git(w...)
			return
		}
		b.git("switch", b.or("BRANCH", b.str("branch")))
	},
	"git.branches.rename": func(b *builder) {
		b.git("branch", "--move", b.or("BRANCH", b.str("branch")), b.names("the new name", "NAME", some(b.str("name"))...))
	},
	"git.branches.remove": func(b *builder) {
		b.git("branch", "--delete # only if nothing would be lost", b.names("the branches", "BRANCH", b.list("branches", "")...))
		b.differ("NOVA also removes a branch with own commits after a question, and keeps a point to return to.")
	},
	"git.combine": func(b *builder) {
		other := b.or("BRANCH", b.str("branch"))
		switch b.str("how") {
		case "on-top":
			b.git("rebase # puts your commits on top", other)
		case "squash":
			b.git("merge", "--squash # everything as one change", other)
		default:
			b.git("merge # combines both histories", other)
		}
	},
	"git.discard": func(b *builder) {
		b.git("restore # throws the changes away", "--staged", "--worktree", "--", b.names("these files", "FILE", b.list("files", "path")...))
		b.differ("The bare command has no way back. NOVA keeps a point to return to.")
	},
	"git.asides.put": func(b *builder) {
		b.git("stash", "push # puts the changes aside", "--message", b.names("its name", "NAME", some(b.str("name"))...))
	},
	"git.copies.create": func(b *builder) {
		w := []any{"worktree", "add # the same project a second time"}
		if b.yes("new") {
			w = append(w, "-b", b.names("a new branch", "BRANCH", some(b.str("branch"))...), "FOLDER")
		} else {
			w = append(w, "FOLDER", b.names("the branch", "BRANCH", some(b.str("branch"))...))
		}
		b.blanks = true
		b.git(w...)
	},

	// Security. Names and ports are fixed by then; the tool depends on the server.
	"security.firewall.set": func(b *builder) {
		n, _ := b.num("port")
		port := fmt.Sprintf("%d/%s", int(n), orText(b.str("proto"), "tcp"))
		from := b.list("from", "")
		switch {
		case b.str("who") == "nobody" || b.str("who") == "others":
			b.run(true, "ufw", "delete", "allow # closes the door", b.w(port, "number and protocol"))
		case len(from) > 0:
			for _, f := range from {
				b.run(true, "ufw", "allow", "from", b.w(f, "only this origin"), "to", "any", "port", strconv.Itoa(int(n)), "proto", b.w(orText(b.str("proto"), "tcp"), ""))
			}
		case b.str("who") == "private":
			for _, f := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"} {
				b.run(true, "ufw", "allow", "from", Word{f, "a private network"}, "to", "any", "port", strconv.Itoa(int(n)), "proto", b.w(orText(b.str("proto"), "tcp"), ""))
			}
		default:
			b.run(true, "ufw", "allow # opens the door for everybody", b.w(port, "number and protocol"))
		}
		b.differ("The bare command has no safety timer. NOVA goes back by itself if nobody confirms in time.")
		b.differ("The line is for ufw. NOVA uses the firewall that runs on this server, or a table of its own.")
	},
	"security.accounts.lock": func(b *builder) {
		b.run(true, "usermod", "--expiredate # nobody can sign in after this day, also not with a key", "1", b.or("ACCOUNT", b.str("account")))
	},
	"security.accounts.group-remove": func(b *builder) {
		b.run(true, "gpasswd", "--delete # takes the account out of the group", b.or("ACCOUNT", b.str("account")), b.names("the group", "GROUP", some(b.str("group"))...))
	},

	// Projects.
	"projects.dependencies.install": func(b *builder) {
		switch b.str("manager") {
		case "pip":
			b.run(false, "pip", "install", "--requirement", "requirements.txt")
		default:
			b.run(false, "npm", "ci # exactly the versions of the lock file")
		}
		b.differ("The line is meant for the folder of the project. NOVA runs it with limits, asks before packages may run scripts of their own, and keeps the state from before.")
	},

	// NOVA itself, on its own console.
	"upd.install": func(b *builder) { b.run(true, "nova", "update") },
	"upd.back":    func(b *builder) { b.run(true, "nova", "update", "--back # to the version before") },
}

func join(dir, name string) string {
	if dir == "" || name == "" || strings.HasPrefix(name, "/") {
		return orText(name, dir)
	}
	return strings.TrimSuffix(dir, "/") + "/" + name
}

func orText(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func some(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

func replace(conflict string) string {
	if conflict == "replace" {
		return "--force # replaces what has the same name"
	}
	return "--no-clobber # never replaces a file"
}

func rights(b *builder, root bool) {
	what := b.names("the files", "FILE", b.list("paths", "")...)
	deep := ""
	if b.yes("inside") {
		deep = "--recursive # everything inside as well"
	}
	if o, g := b.str("owner"), b.str("group"); o != "" || g != "" {
		if g != "" {
			g = ":" + g
		}
		b.run(root || o != "", "chown # gives it to another account", deep, b.w(o+g, "owner and group"), "--", what)
	}
	if m := b.str("file.mode"); m != "" {
		b.run(root, "chmod # sets who may read, change and run", deep, b.w(m, "the rights as a number"), "--", what)
	}
	if m := b.str("folder.mode"); m != "" && b.yes("inside") {
		b.differ("Folders get " + m + " and files the other number. chmod --recursive would give both the same.")
	}
	if len(b.lines) == 0 {
		b.run(root, "chmod", "RIGHTS", "--", what)
		b.blanks = true
	}
	b.differ("NOVA remembers the owners and rights from before for 30 days.")
}

func control(b *builder, verb string) {
	l := append(some(b.str("unit")), b.list("also", "")...)
	b.run(true, "systemctl", verb, b.names("the service", "UNIT", l...))
	b.differ("NOVA waits for the result and says why if it fails.")
}

func dnf(b *builder, line string) {
	b.differ("The line is for Debian and Ubuntu. On Fedora and its relatives it is “" + line + "”.")
}

// packages are not part of the input: the plan names them.
func (b *builder) packages() Word {
	w := b.or("PACKAGE", b.str("name"))
	// The name of a plan can be a sentence about several packages.
	if strings.ContainsAny(w.Text, " '$") {
		b.blanks = true
		return Word{"PACKAGE", "the packages of the plan"}
	}
	return w
}

func (b *builder) id(path, blank string) Word {
	n, ok := b.num(path)
	if !ok || n <= 0 {
		b.blanks = true
		return Word{blank, "the number of the program"}
	}
	return Word{strconv.FormatInt(int64(n), 10), "the number of the program"}
}

func (b *builder) engine() string {
	if b.str("engine") == "podman" {
		return "podman"
	}
	return "docker"
}

func (b *builder) targets() (engine string, names []Word) {
	engine = "docker"
	if l := b.list("targets", "engine"); len(l) > 0 && l[0] == "podman" {
		engine = l[0]
	}
	l := b.list("targets", "name")
	if len(l) == 0 {
		l = b.list("targets", "id")
	}
	return engine, b.names("the containers", "CONTAINER", l...)
}

func containers(b *builder, verb string) {
	e, names := b.targets()
	w := []any{e, verb}
	if n, ok := b.num("timeoutSec"); ok && !strings.HasPrefix(verb, "start") && !strings.Contains(verb, "pause") {
		w = append(w, "--time # seconds until it is ended", strconv.Itoa(int(n)))
	}
	b.run(false, append(w, names)...)
	b.docker()
}

// docker says what the access to the engine means.
func (b *builder) docker() {
	b.differ("Your account needs access to the container engine for this, or sudo. NOVA checks your role instead.")
}

func (b *builder) git(words ...any) {
	head := []any{"git"}
	if d := b.str("dir"); d != "" {
		head = append(head, "-C # in this folder", b.w(d, ""))
	} else if b.str("project") != "" {
		b.differ("The line is meant for the folder of the project.")
	}
	b.run(false, append(head, words...)...)
}

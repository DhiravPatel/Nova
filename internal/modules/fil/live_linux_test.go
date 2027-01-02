package fil

import (
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

// follow opens a folder as a window does, and waits until all of it is there.
func (b *bed) follow(in M) *rpc.Call {
	b.t.Helper()
	c := b.dev.Stream("files.folder", in)
	for {
		if p := message[filapi.FolderMessage](b.t, c); p.Page != nil && !p.Page.Partial {
			return c
		}
	}
}

func TestFIL19_T01_T07_WithinASecond(t *testing.T) {
	b := start(t)
	c := b.follow(M{"path": b.d})
	at := time.Now()
	b.put("new", "1")
	for {
		if m := message[filapi.FolderMessage](t, c); m.Changes != nil && len(m.Changes.Put) == 1 && m.Changes.Put[0].Name == "new" {
			break
		}
	}
	if took := time.Since(at); took > time.Second {
		t.Errorf("seen after %v", took)
	}
	b.As("Guest").Refused("files.list", M{"path": b.d}, "", "NO-PERMISSION")
}

// The whole project is followed, also folders that come later. What tools
// write all the time is left out.
func TestFIL19_WholeProject(t *testing.T) {
	b := start(t)
	b.put("src/deep/a.go", "1")
	b.put("node_modules/x/i.js", "1")
	b.put("package.json", "{}")
	c := b.follow(M{"path": b.d, "deep": true})
	for {
		if m := message[filapi.FolderMessage](t, c); m.Deep != nil {
			if m.Deep.Folders != 2 || m.Deep.Partial {
				t.Errorf("%+v", m.Deep)
			}
			break
		}
	}
	inside := func(want string) {
		t.Helper()
		for {
			if m := message[filapi.FolderMessage](t, c); m.Changes != nil {
				for _, n := range m.Changes.Inside {
					if string(n) == want {
						return
					}
					if n == "node_modules" {
						t.Error("dependencies are followed")
					}
				}
			}
		}
	}
	b.put("node_modules/x/j.js", "1")
	b.put("src/deep/a.go", "2")
	inside("src")
	b.put("src/later/b.go", "1")
	inside("src")
	time.Sleep(700 * time.Millisecond)
	b.put("src/later/b.go", "2")
	inside("src")
}

func TestFIL19_T03_ABuildStaysCalm(t *testing.T) {
	b := start(t)
	c := b.follow(M{"path": b.d})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 3000 {
			_ = os.WriteFile(fmt.Sprintf("%s/o%d", b.d, i), nil, 0o644)
			time.Sleep(time.Millisecond)
		}
		_ = os.WriteFile(b.d+"/last", nil, 0o644)
	}()
	began, updates := time.Now(), 0
	for over := false; !over; {
		m := message[filapi.FolderMessage](t, c)
		updates++
		select {
		case <-done:
			over = true
		default:
		}
		if m.Changes != nil {
			for _, e := range m.Changes.Put {
				over = over || e.Name == "last"
			}
		}
	}
	if most := int(time.Since(began).Seconds()*2) + 2; updates > most {
		t.Errorf("%d updates in %v, at most %d", updates, time.Since(began), most)
	}
}

// The limit counts for a whole account, so this does not run as root.
func TestFIL19_T02_TheLimitOfTheSystem(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("would keep other programs of root from watching")
	}
	b := start(t)
	var held []int
	free := func() {
		for _, fd := range held {
			unix.Close(fd)
		}
		held = nil
	}
	defer free()
	for {
		fd, err := unix.InotifyInit1(unix.IN_CLOEXEC)
		if err != nil {
			break
		}
		if held = append(held, fd); len(held) > 2000 {
			t.Skip("this system has no limit that could be reached")
		}
	}
	c := b.follow(M{"path": b.d})
	for {
		if m := message[filapi.FolderMessage](t, c); m.Polling != "" {
			if m.Polling != "limit" || m.Setting != "fs.inotify.max_user_instances" || m.Value == 0 {
				t.Errorf("%+v", m)
			}
			return
		}
	}
}

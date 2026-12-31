// Package static is the program behind a static part of a project.
package static

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// Serve serves the files of a folder on this server only. It is the program
// behind a static part: files whose name begins with a dot are not there, no
// folder is listed, and no link leads out.
func Serve(ctx context.Context, dir string, port int) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: files(root), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10}
	go func() { //nolint:gosec // the order to stop has come, the last answers get three seconds
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	fmt.Println("Serving the files of this folder on port", port)
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func files(root *os.Root) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.Set("Allow", "GET, HEAD")
			http.Error(w, "Only reading is possible here.", http.StatusMethodNotAllowed)
			return
		}
		p := path.Clean("/" + r.URL.Path)
		if strings.Contains(p, "/.") || strings.ContainsRune(p, 0) {
			missing(w, root)
			return
		}
		name := strings.TrimPrefix(p, "/")
		if name == "" {
			name = "."
		}
		f, st, err := open(root, name)
		if err == nil && st.IsDir() {
			f.Close()
			if !strings.HasSuffix(r.URL.Path, "/") {
				to := (&url.URL{Path: p + "/", RawQuery: r.URL.RawQuery}).String()
				http.Redirect(w, r, to, http.StatusTemporaryRedirect) //nolint:gosec // p is cleaned and begins with exactly one /
				return
			}
			f, st, err = open(root, path.Join(name, "index.html"))
		}
		if err != nil || !st.Mode().IsRegular() {
			if err == nil {
				f.Close()
			}
			missing(w, root)
			return
		}
		defer f.Close()
		http.ServeContent(w, r, st.Name(), st.ModTime(), f)
	})
}

func open(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	// A FIFO would block; looking first is enough, because only files of the
	// person lie here and a wait hurts nobody else.
	if st, err := root.Stat(name); err != nil {
		return nil, nil, err
	} else if !st.IsDir() && !st.Mode().IsRegular() {
		return nil, nil, os.ErrNotExist
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
	}
	return f, st, err
}

func missing(w http.ResponseWriter, root *os.Root) {
	if f, st, err := open(root, "404.html"); err == nil {
		defer f.Close()
		if st.Mode().IsRegular() {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.Copy(w, f)
			return
		}
	}
	http.Error(w, "There is no such page.", http.StatusNotFound)
}

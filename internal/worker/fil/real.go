package fil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

// real tells where a path leads when all links are followed. Core decides with
// it whether the path lies in a project of the person (PRM-05-E1). What does
// not exist yet lies where its nearest folder is.
func (s *Service) real(_ *ops.Call, in filapi.PathIn) (filapi.Real, error) {
	if err := in.Path.CheckPath(); err != nil {
		return filapi.Real{}, err
	}
	out := filapi.Real{Home: s.home}
	if h, err := filepath.EvalSymlinks(string(s.home)); err == nil {
		out.Home = Name(h)
	}
	p, rest := string(in.Path), ""
	for {
		r, err := filepath.EvalSymlinks(p)
		if err == nil {
			out.Path = Name(filepath.Join(r, rest))
			return out, nil
		}
		if !errors.Is(err, fs.ErrNotExist) || p == "/" {
			return out, fault.NotFound()
		}
		// A link into nothing: whoever writes there creates its target.
		if _, err := os.Lstat(p); err == nil {
			return out, fault.NotFound()
		}
		p, rest = filepath.Dir(p), filepath.Join(filepath.Base(p), rest)
	}
}

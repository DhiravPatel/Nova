// Package follow reads the messages of a long operation in another part.
package follow

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/nova-desktop/nova/internal/core"
)

// Each calls fn for every message until the operation is over. The operation
// ends when the context of c ends.
func Each[T any](c *core.Ctx, p core.Part, op string, in any, fn func(T)) error {
	call, err := core.Open(c, p, op, in)
	if err != nil {
		return err
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			if c.Err() != nil {
				return c.Err()
			}
			return err
		}
		var m T
		if f.Message == nil {
			continue
		}
		if err := json.Unmarshal(f.Message, &m); err != nil {
			return err
		}
		fn(m)
	}
}

// Tell announces something about a project or a repository to the person who
// did it. Others are not told, because the name alone may be too much for them.
func Tell(c *core.Ctx, name string, o core.Object, d core.Data) {
	if d == nil {
		d = core.Data{}
	}
	if c.Person == nil {
		c.K.Emit(name, o, d)
		return
	}
	d["by"] = c.Person.Name
	c.K.EmitTo(c.Person.ID, name, o, d)
}

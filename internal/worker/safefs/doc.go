// Package safefs is how the parts of the Session Worker touch files.
//
// The rules behind it:
//
//   - Never check a path and then use it. Open the folder once (Open, Locate)
//     and work relative to the opened folder with a plain name. If somebody
//     exchanges a link in between, the work still happens in the right place.
//   - Names are bytes. Linux allows everything except "/" and NUL. In JSON a
//     name travels as Name (see there), which loses nothing. Show names to
//     people, and put them into messages, only through Name.Display.
//   - Paths from a browser are checked with Name.CheckPath: absolute, without
//     ".", ".." or empty parts. Single names are checked with Name.Check.
//   - Nothing here follows a link at the last step, except Resolve, which does
//     so knowingly and one step at a time.
//   - Opening never waits for a FIFO and never starts a device: OpenFile
//     returns ErrSpecial for everything that is not an ordinary file.
//
// The usual ways to use it:
//
//	d, base, err := safefs.Locate(in.Path) // parent folder, opened, and the last name
//	defer d.Close()
//	st, err := d.Lstat(base)               // about the entry itself, not a link's target
//	f, st, err := d.OpenFile(base)         // for reading, ordinary files only
//
// Saving a file (rule FIL-R3 and FIL-R5):
//
//	st, err := safefs.WriteFile(in.Path, bytes.NewReader(content), safefs.WriteOptions{IfVersion: in.Version})
//	if errors.Is(err, safefs.ErrChanged) { ... somebody else was faster ... }
//
// WriteFile follows a link to its target and keeps the link, keeps mode, owner,
// group and extended attributes, and exchanges the content in one step. Where
// an exchange would damage something (hard links, a file of another owner, a
// folder without write access) it writes into the existing file, after the new
// content was stored completely beside it if that is possible.
//
// Info.Version changes whenever content or attributes change; use it to notice
// changes made elsewhere.
//
// Errors are those of the system (errors.Is(err, fs.ErrNotExist) and so on).
// Fault turns them into a sentence for a person.
package safefs

package safefs

import (
	"context"
	"errors"
	"io/fs"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
)

// Full reports whether an error means that a disk or a quota is full.
func Full(err error) bool { return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) }

// Fault turns an error of the system into words. n is the name that the
// person knows; it may be empty.
func Fault(err error, n Name) error {
	if err == nil {
		return nil
	}
	var f *fault.Fault
	if errors.As(err, &f) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	what := "This item"
	if n != "" {
		what = "“" + n.Display() + "”"
	}
	mk := func(st int, code, msg, next string) error {
		return fault.New(st, code, msg, next).With("name", n.Wire()).WithDetail(err.Error())
	}
	switch {
	case Full(err):
		return fault.Spec("FIL-03-E2").WithStatus(507).WithDetail(err.Error())
	case errors.Is(err, ErrProtected):
		return mk(403, "FIL-PROTECTED", what+" is needed by Linux or by NOVA and stays where it is.", "Choose something inside that you created yourself.")
	case errors.Is(err, ErrOtherDisk):
		return mk(409, "FIL-OTHER-DISK", "Another disk is mounted at "+what+".", "Open that disk by itself.")
	case errors.Is(err, ErrChanged):
		return mk(409, "FIL-CHANGED", what+" was changed in the meantime.", "Look at the present state and try again.")
	case errors.Is(err, ErrSpecial):
		return mk(422, "FIL-SPECIAL", what+" is not an ordinary file but a connection to a program or a device.", "It cannot be opened, copied or downloaded.")
	case errors.Is(err, ErrDamaged):
		return mk(500, "FIL-DAMAGED", "The copy of "+what+" differs from the original.", "Check the health of the disk and copy again.")
	case errors.Is(err, unix.EBUSY):
		return mk(409, "FIL-BUSY", what+" is in use by the system.", "If a disk is mounted there, it has to be released first.")
	case errors.Is(err, fs.ErrPermission):
		return mk(403, "FIL-NO-ACCESS", "Your Linux account may not do this with "+what+".", "Ask the owner of the file or an administrator for access.")
	case errors.Is(err, fs.ErrNotExist):
		return mk(404, "FIL-GONE", what+" was moved or deleted.", "Refresh the folder.")
	case errors.Is(err, fs.ErrExist), errors.Is(err, unix.ENOTEMPTY):
		return mk(409, "FIL-NAME-TAKEN", "There is already something called "+what+".", "Choose another name.")
	case errors.Is(err, unix.EROFS):
		return mk(409, "FIL-READ-ONLY", "This disk can only be read.", "Look at its state in Disks.")
	case errors.Is(err, unix.ENAMETOOLONG):
		return mk(422, "INVALID", "This name or path is too long for the disk.", "Choose a shorter name.")
	case errors.Is(err, unix.ENOTDIR):
		return mk(409, "FIL-NOT-A-FOLDER", what+" is not a folder.", "Refresh the view.")
	case errors.Is(err, unix.EISDIR):
		return mk(409, "FIL-IS-A-FOLDER", what+" is a folder.", "Choose a file.")
	case errors.Is(err, unix.ELOOP):
		return mk(409, "FIL-LINK", what+" is a link that leads back to itself or was exchanged.", "Refresh the folder.")
	case errors.Is(err, unix.EFBIG):
		return mk(413, "FIL-TOO-LARGE", what+" is too large for this.", "Use a smaller file or another disk.")
	case errors.Is(err, unix.EILSEQ):
		return mk(422, "INVALID", "This disk does not allow this name.", "Choose another name.")
	case errors.Is(err, unix.EMFILE), errors.Is(err, unix.ENFILE):
		return mk(503, "FIL-TOO-MANY-OPEN", "Too many files are open right now.", "Close some windows and try again.")
	case errors.Is(err, unix.EIO):
		return mk(500, "FIL-DISK-ERROR", "The disk reports an error at "+what+".", "Look at its health in Disks, and make a copy of important data soon.")
	}
	return err
}

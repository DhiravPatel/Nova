package entrance

import (
	"io/fs"

	"github.com/nova-desktop/nova/internal/fault"
)

func Read(kind, first string, f fs.FS) ([]FoundSite, error) { return nil, fault.Unsupported("Read") }

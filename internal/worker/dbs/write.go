package dbs

import (
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// OpExportWrite takes the bytes of an export and stores them as a new file of
// the person. What exists is never replaced, and the file appears under its
// name only when it is complete.
const OpExportWrite = "databases.export.write"

type ExportWrite struct {
	Folder safefs.Name `json:"folder"`
	File   safefs.Name `json:"file"`
}

type ExportWritten struct {
	Path safefs.Name `json:"path"`
	Size int64       `json:"size"`
}

// RegisterExport adds the operation for exports.
func RegisterExport(r *ops.Registry) {
	ops.Stream(r, OpExportWrite, exportWrite)
}

func exportWrite(_ *ops.Call, in ExportWrite, s *rpc.Stream) error {
	if err := in.Folder.CheckPath(); err != nil {
		return err
	}
	if in.File.Check() != nil {
		return fault.Invalid("file", "This is no name for a file.")
	}
	d, err := safefs.Open(in.Folder)
	if err != nil {
		return safefs.Fault(err, in.Folder)
	}
	defer d.Close()
	w, err := d.WriteFile(in.File, s.Reader(), safefs.WriteOptions{New: true})
	if err != nil {
		return safefs.Fault(err, in.File)
	}
	return s.Send(ExportWritten{in.Folder.Join(in.File), w.Size})
}

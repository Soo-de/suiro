package gitcollector

import (
	"context"
	"errors"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

var errNotImplemented = errors.New("gitcollector: not implemented")

// FolderConfig configures a Folder.
type FolderConfig struct {
	Renderer     rpc.Renderer     // required
	MessageLimit int              // > 0
	ObjectLimit  int              // > 0
	FileLimit    int64            // > 0; a larger file is sent truncated
	ArchiveLimit int64            // > 0; regular files summing above it are not read
	Now          func() time.Time // nil = time.Now
}

// Folder reads git sources from a local folder.
type Folder struct{}

// OpenFolder reads dir.
func OpenFolder(dir string, cfg FolderConfig) (*Folder, error) {
	return nil, errNotImplemented
}

// Read returns the snapshot of src as the folder holds it.
func (f *Folder) Read(ctx context.Context, src model.Source) (model.Snapshot, error) {
	return model.Snapshot{}, errNotImplemented
}

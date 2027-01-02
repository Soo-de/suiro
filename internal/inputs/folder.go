package inputs

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

// maxRegistrationEntries is the most entries a scan walks, the root aside.
const maxRegistrationEntries = 10000

// RegistrationFile is one registration file of the last scan.
type RegistrationFile struct {
	Path    string // in the folder, "/"-separated
	Kind    string // model.EnvironmentFileKind or ApplicationFileKind, of the last valid version; "" if never valid
	Name    string // environment name or application source ID of the last valid version; "" if never valid
	Refused string // why the current content did not load or could not be read; "" when it loaded
	LeftOut string // why the last valid version's record is not in force; "" when in force or none
	// Identity is that of the last valid version; of a file never valid, what
	// its content says.
	Identity FileIdentity
}

// FileIdentity is what a registration file says it registers. A field is ""
// when not known.
type FileIdentity struct {
	Kind, Name  string // Name is the file's own name field, not a source ID
	Team        string // only for an application
	Environment string // of an environment file, its Name
}

// InForce reports whether the file's last valid version is in force.
func (f RegistrationFile) InForce() bool { return f.Name != "" && f.LeftOut == "" }

// LoadRegistrationsFolder reads the registrations folder fsys once, with
// nothing in force before, and returns the records in force and every
// registration file, sorted by Path. It reads only through fsys. It errors
// only when the folder cannot be read whole: the root is missing or not a
// folder, a subfolder cannot be listed, or it holds more than
// maxRegistrationEntries entries.
func LoadRegistrationsFolder(fsys fs.FS) (*Registrations, []RegistrationFile, error) {
	scanned, err := scanRegistrations(fsys)
	if err != nil {
		return nil, nil, err
	}
	folder := newRegistrationFolder(nil)
	folder.update(scanned)
	regs, err := folder.records()
	if err != nil {
		return nil, nil, err
	}
	return regs, folder.list(), nil
}

// scannedFile is one registration file as a scan found it: its content, or
// why it could not be read.
type scannedFile struct {
	path string
	data []byte
	err  error
}

// scanRegistrations reads every .yaml and .yml file of fsys, in subfolders
// too, skipping hidden entries and symlinked folders. It errors, changing
// nothing, when the folder cannot be read whole; a file that cannot be read
// is returned with its error instead.
func scanRegistrations(fsys fs.FS) ([]scannedFile, error) {
	var out []scannedFile
	entries := 0
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			if !d.IsDir() {
				return errors.New("not a folder")
			}
			return nil
		}
		if entries++; entries > maxRegistrationEntries {
			return fmt.Errorf("the folder holds more than %d entries", maxRegistrationEntries)
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || !isRegistrationName(p) {
			return nil
		}
		// A symlink counts as the file it names; a symlinked folder is not
		// descended, so the walk cannot loop.
		if d.Type()&fs.ModeSymlink != 0 {
			info, err := fs.Stat(fsys, p)
			if err != nil {
				out = append(out, scannedFile{path: p, err: err})
				return nil
			}
			if !info.Mode().IsRegular() {
				return nil
			}
		} else if !d.Type().IsRegular() {
			return nil
		}
		data, err := readLimited(fsys, p)
		out = append(out, scannedFile{path: p, data: data, err: err})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b scannedFile) int { return strings.Compare(a.path, b.path) })
	return out, nil
}

// isRegistrationName reports whether a scan reads the file at p: its name
// ends in .yaml or .yml, in that case.
func isRegistrationName(p string) bool {
	return strings.HasSuffix(p, ".yaml") || strings.HasSuffix(p, ".yml")
}

// readLimited reads name, no further than one byte past what a platform file
// may hold.
func readLimited(fsys fs.FS, name string) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, maxYAMLBytes+1))
}

// folderFile is what is kept of one registration file between scans.
type folderFile struct {
	sum     [sha256.Size]byte // of the content last decoded
	decoded bool              // sum is of the current content
	valid   *registration     // the last valid version; nil if never valid
	stated  FileIdentity      // what the current content says it is
	refused string
	leftOut string
}

// registrationFolder keeps the files of a registrations folder across scans,
// so each file's last valid version, refusal and incumbency survive. It is
// not safe for concurrent use.
type registrationFolder struct {
	// accept, when set, refuses a parsed record, as if it were invalid.
	accept  func(registration) error
	files   map[string]*folderFile
	inForce map[string]recordKey // the key each path has in force
}

func newRegistrationFolder(accept func(registration) error) *registrationFolder {
	return &registrationFolder{accept: accept, files: map[string]*folderFile{}, inForce: map[string]recordKey{}}
}

// folderEvent is a refusal or a left-out reason that is new.
type folderEvent struct {
	path    string
	refused bool // a refusal; else a left-out reason
	text    string
}

// folderChange is what an update changed.
type folderChange struct {
	files  bool // what list returns
	edited bool // a file took a new valid version
	moved  bool // a path came into force or left it, even with the same record
}

// update takes a scan and returns what it changed and the events to log, in
// path order. Only files whose content changed are parsed.
func (f *registrationFolder) update(scanned []scannedFile) (folderChange, []folderEvent) {
	change, events := f.intake(scanned)
	leftOut, inForce := resolve(f.files, f.inForce)
	change.moved = !maps.Equal(f.inForce, inForce)
	f.inForce = inForce
	for _, p := range sortedKeys(f.files) {
		ff := f.files[p]
		reason := leftOut[p]
		if reason == ff.leftOut {
			continue
		}
		if reason != "" {
			events = append(events, folderEvent{path: p, text: reason})
		}
		ff.leftOut = reason
		change.files = true
	}
	change.files = change.files || change.moved
	slices.SortStableFunc(events, func(a, b folderEvent) int { return strings.Compare(a.path, b.path) })
	return change, events
}

// intake takes the scanned files in: a file with new content is parsed and
// accepted or refused, a read error refuses it, a file gone from the scan is
// dropped. It returns the refusals as events.
func (f *registrationFolder) intake(scanned []scannedFile) (folderChange, []folderEvent) {
	var change folderChange
	var events []folderEvent
	seen := make(map[string]bool, len(scanned))
	for _, s := range scanned {
		seen[s.path] = true
		ff := f.files[s.path]
		if ff == nil {
			ff = &folderFile{}
			f.files[s.path] = ff
			change.files = true
		}
		if s.err != nil {
			if text := s.err.Error(); text != ff.refused {
				ff.refused = text
				events = append(events, folderEvent{path: s.path, refused: true, text: text})
				change.files = true
			}
			ff.decoded, ff.stated = false, FileIdentity{}
			continue
		}
		sum := sha256.Sum256(s.data)
		if ff.decoded && sum == ff.sum {
			continue
		}
		ff.sum, ff.decoded = sum, true
		change.files = true
		g, stated, err := parseRegistration(s.data)
		ff.stated = stated
		if err == nil && f.accept != nil {
			err = f.accept(g)
		}
		if err != nil {
			ff.refused = err.Error()
			events = append(events, folderEvent{path: s.path, refused: true, text: ff.refused})
			continue
		}
		ff.valid, ff.refused = &g, ""
		change.edited = true
	}
	for p := range f.files {
		if !seen[p] {
			delete(f.files, p)
			change.files = true
		}
	}
	return change, events
}

// records derives the records in force.
func (f *registrationFolder) records() (*Registrations, error) {
	var envs []model.EnvironmentSpec
	var apps []model.ApplicationSpec
	for _, p := range sortedKeys(f.inForce) {
		if g := f.files[p].valid; g.env != nil {
			envs = append(envs, *g.env)
		} else {
			apps = append(apps, *g.app)
		}
	}
	return derive(envs, apps)
}

// list returns every file, sorted by Path.
func (f *registrationFolder) list() []RegistrationFile {
	out := make([]RegistrationFile, 0, len(f.files))
	for _, p := range sortedKeys(f.files) {
		ff := f.files[p]
		rf := RegistrationFile{Path: p, Refused: ff.refused, LeftOut: ff.leftOut, Identity: ff.stated}
		if ff.valid != nil {
			k := ff.valid.key()
			rf.Kind, rf.Name = k.kind, k.name
			rf.Identity = ff.valid.identity()
		}
		out = append(out, rf)
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

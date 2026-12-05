package inputs

import (
	"errors"

	"github.com/Soo-de/suiro/internal/model"
)

var (
	// ErrInvalidRegistrations is wrapped by every error of LoadRegistrations.
	ErrInvalidRegistrations = errors.New("inputs: invalid registrations file")
	// ErrUnknownEnvironment is wrapped when a named environment is not declared.
	ErrUnknownEnvironment = errors.New("inputs: environment not declared")
)

var errNotImplemented = errors.New("inputs: not implemented")

// Registrations is a valid registrations file. It is immutable.
type Registrations struct{}

// LoadRegistrations reads and validates a registrations file (see
// model.RegistrationsFile).
func LoadRegistrations(data []byte) (*Registrations, error) {
	return nil, errNotImplemented
}

// Environments returns the declared environments, sorted.
func (r *Registrations) Environments() []string {
	return nil
}

// Sources returns the sources of environment, sorted by ID.
func (r *Registrations) Sources(environment string, profile model.ClusterProfile) ([]model.Source, error) {
	return nil, errNotImplemented
}

// Problems returns the registration-overlap warnings of environment, sorted
// by Subject.
func (r *Registrations) Problems(environment string) []model.Problem {
	return nil
}

package inputs

import (
	"errors"

	"github.com/Soo-de/suiro/internal/model"
)

// ErrInvalidProfile is wrapped by every error of LoadProfile.
var ErrInvalidProfile = errors.New("inputs: invalid cluster profile file")

var errNotImplemented = errors.New("inputs: not implemented")

// LoadProfile reads and validates a cluster profile file.
func LoadProfile(data []byte) (model.ClusterProfile, error) {
	return model.ClusterProfile{}, errNotImplemented
}

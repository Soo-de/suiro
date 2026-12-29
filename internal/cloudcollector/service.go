package cloudcollector

import (
	"errors"
	"time"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/clusterread"
	"github.com/Soo-de/suiro/internal/collector"
	"github.com/Soo-de/suiro/internal/model"
)

// ServiceConfig configures a Service, see collector.Config for the bounds.
type ServiceConfig struct {
	Reader                  collector.Reader // required
	PollInterval, Heartbeat time.Duration
	Workers                 int
	Clock                   collector.Clock // nil = the system clock
}

// NewService returns cloud-collector's rpc.Collector, for aws and cluster
// sources. No failure pauses other sources: AWS says no time to wait until,
// and the next poll is minutes away.
func NewService(cfg ServiceConfig) (*collector.Service, error) {
	return collector.New(collector.Config{
		Kinds:        []model.SourceKind{model.SourceAWS, model.SourceCluster},
		Reader:       cfg.Reader,
		Failure:      failure,
		PollInterval: cfg.PollInterval,
		Heartbeat:    cfg.Heartbeat,
		Workers:      cfg.Workers,
		Clock:        cfg.Clock,
	})
}

// failure maps a failed read to the source's state: an identity that is
// missing, not accepted or not allowed is an access error, everything else a
// read error without a Reason.
func failure(err error) collector.Failure {
	for _, denied := range []error{
		awsread.ErrAccessDenied, awsread.ErrCredentials,
		clusterread.ErrAccessDenied, clusterread.ErrUnauthorized,
	} {
		if errors.Is(err, denied) {
			return collector.Failure{State: model.SourceAccessError, Reason: model.ReasonAccessDenied}
		}
	}
	return collector.Failure{State: model.SourceReadError}
}

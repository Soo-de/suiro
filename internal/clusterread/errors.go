package clusterread

import (
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Errors a read reports; match them with errors.Is.
var (
	ErrNotInCluster = errors.New("clusterread: not running in a Kubernetes cluster")
	// ErrAccessDenied: the API answered 403.
	ErrAccessDenied = errors.New("clusterread: the cluster role does not allow listing namespaces")
	// ErrUnauthorized: the API answered 401.
	ErrUnauthorized = errors.New("clusterread: the Kubernetes API did not accept the service account token")
	// ErrReadTimeout: one read outlasted the Reader's timeout.
	ErrReadTimeout = errors.New("clusterread: the read did not finish within its time limit")
)

// apiError puts the failure of one call into our own words. err is never
// wrapped: it can hold the API server's address and a changing port, which
// would also make every failure a new status. The reason is a free string from
// the server, so only the ones Kubernetes defines are printed.
func apiError(err error) error {
	switch reason := apierrors.ReasonForError(err); reason {
	case metav1.StatusReasonForbidden:
		return ErrAccessDenied
	case metav1.StatusReasonUnauthorized:
		return ErrUnauthorized
	case metav1.StatusReasonNotFound, metav1.StatusReasonAlreadyExists, metav1.StatusReasonConflict,
		metav1.StatusReasonGone, metav1.StatusReasonInvalid, metav1.StatusReasonServerTimeout,
		metav1.StatusReasonStoreReadError, metav1.StatusReasonTimeout, metav1.StatusReasonTooManyRequests,
		metav1.StatusReasonBadRequest, metav1.StatusReasonMethodNotAllowed, metav1.StatusReasonNotAcceptable,
		metav1.StatusReasonRequestEntityTooLarge, metav1.StatusReasonUnsupportedMediaType,
		metav1.StatusReasonInternalError, metav1.StatusReasonExpired, metav1.StatusReasonServiceUnavailable:
		return fmt.Errorf("clusterread: the Kubernetes API answered %s", reason)
	default:
		return errors.New("clusterread: got no usable answer from the Kubernetes API (check the NetworkPolicy and the API server)")
	}
}

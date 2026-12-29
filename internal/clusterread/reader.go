package clusterread

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/go-logr/logr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"

	"github.com/Soo-de/suiro/internal/model"
)

const (
	pageSize  = 500
	userAgent = "suiro-cloud-collector"
)

var namespaces = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}

// client-go logs through klog, with server addresses, past our log output. The
// setting is process-wide because a rotated token that cannot be read is logged
// without the request's context; it is made at init because SetLogger is not
// safe for concurrent use.
func init() { klog.SetLogger(logr.Discard()) }

// Reader reads one cluster's namespaces. It is safe for concurrent use.
type Reader struct {
	client  dynamic.Interface
	timeout time.Duration
}

// InCluster returns a Reader of the cluster the program runs in, with the
// pod's service account. It returns ErrNotInCluster outside a cluster.
func InCluster(timeout time.Duration) (*Reader, error) {
	cfg, err := rest.InClusterConfig()
	switch {
	case errors.Is(err, rest.ErrNotInCluster):
		return nil, ErrNotInCluster
	case err != nil:
		return nil, errors.New("clusterread: the pod's service account could not be read")
	}
	return NewReader(cfg, timeout)
}

// NewReader returns a Reader over a copy of cfg; timeout bounds one Read. A
// token file in cfg is read again as it rotates.
func NewReader(cfg *rest.Config, timeout time.Duration) (*Reader, error) {
	if cfg == nil || timeout <= 0 {
		return nil, errors.New("clusterread: NewReader needs a config and a positive timeout")
	}
	own := rest.CopyConfig(cfg)
	own.UserAgent = userAgent
	// Warnings would go to client-go's own logger.
	own.WarningHandler, own.WarningHandlerWithContext = nil, rest.NoWarnings{}
	client, err := dynamic.NewForConfig(own)
	if err != nil {
		return nil, errors.New("clusterread: the Kubernetes client configuration is not valid")
	}
	return &Reader{client: client, timeout: timeout}, nil
}

// Read returns every namespace of the cluster as objects of source, sorted by
// Key: all of them, or an error and none. A caller that cancels ctx or lets it
// expire gets ctx.Err().
func (r *Reader) Read(ctx context.Context, source model.SourceID) ([]model.Object, error) {
	bounded, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	var objects []model.Object
	options := metav1.ListOptions{Limit: pageSize}
	for {
		page, err := r.client.Resource(namespaces).List(bounded, options)
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case bounded.Err() != nil:
			return nil, ErrReadTimeout
		default:
			return nil, apiError(err)
		}
		for i := range page.Items {
			item := &page.Items[i]
			raw, err := item.MarshalJSON()
			if err != nil {
				return nil, fmt.Errorf("clusterread: namespace %q: %w", item.GetName(), err)
			}
			body, err := model.ReduceBody(model.KindNamespace, raw)
			if err != nil {
				return nil, fmt.Errorf("clusterread: namespace %q: %w", item.GetName(), err)
			}
			objects = append(objects, model.Object{
				Kind:   model.KindNamespace,
				Key:    model.NewObjectKey(model.KindNamespace, item.GetNamespace(), item.GetName()),
				Origin: model.Origin{Source: source},
				Body:   body,
			})
		}
		if options.Continue = page.GetContinue(); options.Continue == "" {
			break
		}
	}
	slices.SortFunc(objects, func(a, b model.Object) int { return cmp.Compare(a.Key, b.Key) })
	return objects, nil
}

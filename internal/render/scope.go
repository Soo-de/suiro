package render

import "github.com/Soo-de/suiro/internal/model"

// clusterScoped lists the built-in cluster-scoped kinds by API group
// ("core" for the empty group): `kubectl api-resources --namespaced=false`
// on Kubernetes 1.37. Any other kind counts as namespaced.
var clusterScoped = func() map[model.ObjectKind]struct{} {
	groups := map[string][]string{
		"core":                         {"Namespace", "Node", "PersistentVolume", "ComponentStatus"},
		"admissionregistration.k8s.io": {"MutatingWebhookConfiguration", "ValidatingWebhookConfiguration", "ValidatingAdmissionPolicy", "ValidatingAdmissionPolicyBinding", "MutatingAdmissionPolicy", "MutatingAdmissionPolicyBinding"},
		"apiextensions.k8s.io":         {"CustomResourceDefinition"},
		"apiregistration.k8s.io":       {"APIService"},
		"authentication.k8s.io":        {"TokenReview", "SelfSubjectReview"},
		"authorization.k8s.io":         {"SubjectAccessReview", "SelfSubjectAccessReview", "SelfSubjectRulesReview"},
		"certificates.k8s.io":          {"CertificateSigningRequest", "ClusterTrustBundle"},
		"flowcontrol.apiserver.k8s.io": {"FlowSchema", "PriorityLevelConfiguration"},
		"networking.k8s.io":            {"IngressClass", "IPAddress", "ServiceCIDR"},
		"node.k8s.io":                  {"RuntimeClass"},
		"rbac.authorization.k8s.io":    {"ClusterRole", "ClusterRoleBinding"},
		"scheduling.k8s.io":            {"PriorityClass"},
		"storage.k8s.io":               {"CSIDriver", "CSINode", "StorageClass", "VolumeAttachment", "VolumeAttributesClass"},
		"resource.k8s.io":              {"DeviceClass", "ResourceSlice", "DeviceTaintRule"},
		"storagemigration.k8s.io":      {"StorageVersionMigration"},
		"internal.apiserver.k8s.io":    {"StorageVersion"},
	}
	set := map[model.ObjectKind]struct{}{}
	for g, kinds := range groups {
		for _, k := range kinds {
			set[model.ObjectKind("k8s:"+g+"/"+k)] = struct{}{}
		}
	}
	return set
}()

func isClusterScoped(kind model.ObjectKind) bool {
	_, ok := clusterScoped[kind]
	return ok
}

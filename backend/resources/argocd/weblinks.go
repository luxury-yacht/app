package argocd

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/luxury-yacht/app/backend/resources/crdfacts"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// openInArgoCD is the web link to an Application's page in Argo CD's UI.
const openInArgoCD = "argocd-open"

// WebLinks are the pages of Argo CD's web UI that its kinds offer.
var WebLinks = []objectaction.FamilyWebLinkDefinition{{ID: openInArgoCD, Label: "Open in Argo CD"}}

// settingsConfigMap holds Argo CD's settings, including `url`, the external
// address its UI is served at (Argo CD util/settings, settingURLKey).
const settingsConfigMap = "argocd-cm"

// webAddress is Argo CD's UI address for one namespace, or why there is none.
type webAddress struct {
	base   *url.URL
	reason string
}

// WebLinks lists the pages of Argo CD's web UI that object offers: an
// Application's own page, at the path Argo's UI links it under
// (applications/<namespace>/<name>). Without a usable address the link is still
// offered, disabled with the reason.
func (r *Resolver) WebLinks(ctx context.Context, object *unstructured.Unstructured) []objectaction.FamilyWebLink {
	if !isArgoCD(object) || !strings.EqualFold(object.GetKind(), "Application") {
		return nil
	}
	address := r.webAddress(ctx, controllerNamespace(object))
	if address.base == nil {
		return []objectaction.FamilyWebLink{{ID: openInArgoCD, DisabledReason: address.reason}}
	}
	page := address.base.JoinPath("applications", object.GetNamespace(), object.GetName())
	return []objectaction.FamilyWebLink{{ID: openInArgoCD, URL: page.String()}}
}

func (r *Resolver) webAddress(ctx context.Context, namespace string) webAddress {
	if r.client == nil || namespace == "" {
		return webAddress{reason: "Argo CD's settings are unavailable."}
	}
	return r.webAddresses.get(namespace, func() webAddress { return r.readWebAddress(ctx, namespace) })
}

func (r *Resolver) readWebAddress(ctx context.Context, namespace string) webAddress {
	// Like the cluster registrations, an unavailable settings read must not hold
	// up the resource request.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	settings, err := r.client.Resource(corev1.SchemeGroupVersion.WithResource("configmaps")).Namespace(namespace).Get(ctx, settingsConfigMap, metav1.GetOptions{})
	where := namespace + "/" + settingsConfigMap
	switch {
	case apierrors.IsForbidden(err):
		return webAddress{reason: "No access to Argo CD's settings (ConfigMap " + where + ")."}
	case apierrors.IsNotFound(err):
		return webAddress{reason: "Argo CD's settings (ConfigMap " + where + ") were not found."}
	case err != nil:
		return webAddress{reason: "Argo CD's settings (ConfigMap " + where + ") could not be read."}
	}
	return parseWebAddress(crdfacts.Text(settings.Object, "data", "url"), where)
}

// parseWebAddress accepts what Argo CD accepts for `url`, an http or https
// address (Argo CD util/settings, ValidateExternalURL), with a host to open.
func parseWebAddress(raw, where string) webAddress {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return webAddress{reason: "Argo CD's web address (url in ConfigMap " + where + ") is not set."}
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return webAddress{reason: "Argo CD's web address (url in ConfigMap " + where + ") is not an http or https URL."}
	}
	return webAddress{base: parsed}
}

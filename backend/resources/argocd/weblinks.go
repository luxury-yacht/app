package argocd

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/luxury-yacht/app/backend/resources/crdfacts"
	corev1 "k8s.io/api/core/v1"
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

// WebLinks lists the pages of Argo CD's web UI that object offers: an
// Application's own page, at the path Argo's UI links it under
// (applications/<namespace>/<name>). Without a usable address there is no page to
// open, so nothing is offered.
func (r *Resolver) WebLinks(ctx context.Context, object *unstructured.Unstructured) []objectaction.FamilyWebLink {
	if !isArgoCD(object) || !strings.EqualFold(object.GetKind(), "Application") {
		return nil
	}
	base := r.webAddress(ctx, controllerNamespace(object))
	if base == nil {
		return nil
	}
	page := base.JoinPath("applications", object.GetNamespace(), object.GetName())
	return []objectaction.FamilyWebLink{{ID: openInArgoCD, URL: page.String()}}
}

// webAddress is the address the namespace's Argo CD installation serves its UI
// at, or nil when its settings cannot be read or do not set one.
func (r *Resolver) webAddress(ctx context.Context, namespace string) *url.URL {
	if settings := r.settings(ctx, namespace); settings != nil {
		return settings.webAddress
	}
	return nil
}

// settings are the namespace's Argo CD installation settings, read once per
// resolver, or nil when they cannot be read.
func (r *Resolver) settings(ctx context.Context, namespace string) *installationSettings {
	if r.client == nil || namespace == "" {
		return nil
	}
	return r.settingsByNamespace.get(namespace, func() *installationSettings { return r.readSettings(ctx, namespace) })
}

func (r *Resolver) readSettings(ctx context.Context, namespace string) *installationSettings {
	// Like the cluster registrations, an unavailable settings read must not hold
	// up the resource request.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	settings, err := r.client.Resource(corev1.SchemeGroupVersion.WithResource("configmaps")).Namespace(namespace).Get(ctx, settingsConfigMap, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	return &installationSettings{
		webAddress:     parseWebAddress(crdfacts.Text(settings.Object, "data", "url")),
		installationID: crdfacts.Text(settings.Object, "data", "installationID"),
	}
}

// parseWebAddress accepts what Argo CD accepts for `url`, an http or https
// address (Argo CD util/settings, ValidateExternalURL), with a host to open.
func parseWebAddress(raw string) *url.URL {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil
	}
	return parsed
}

package argocd

import (
	"context"
	"encoding/base64"
	"github.com/luxury-yacht/app/backend/resources/crdfacts"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const clusterSecretSelector = "argocd.argoproj.io/secret-type=cluster"

// localServer is how Argo CD addresses the cluster it runs in, which is the
// cluster that holds its Applications.
const localServer = "https://kubernetes.default.svc"

// inClusterName is the name Argo CD gives its own cluster without a Secret.
const inClusterName = "in-cluster"

func (d Destination) DisplayName() string {
	if d.Name != "" {
		return d.Name
	}
	if d.ResolvedName != "" {
		return d.ResolvedName
	}
	return d.Server
}

// TableDestination enriches only the destination shown by Application and
// ApplicationSet rows. AppProject destinations remain in its policy overview.
func (r *Resolver) TableDestination(ctx context.Context, object *unstructured.Unstructured) string {
	var destination *Destination
	switch strings.ToLower(object.GetKind()) {
	case "application":
		destination = read[Destination](object.Object, "spec", "destination")
	case "applicationset":
		destination = read[Destination](object.Object, "spec", "template", "spec", "destination")
	}
	if destination == nil {
		return ""
	}
	r.resolve(ctx, controllerNamespace(object), destination)
	return destination.DisplayName()
}

func (r *Resolver) EnrichFacts(ctx context.Context, object *unstructured.Unstructured, facts *Facts) {
	if facts == nil {
		return
	}
	namespace := controllerNamespace(object)
	if facts.Application != nil {
		r.resolve(ctx, namespace, &facts.Application.Spec.Destination)
	}
	if facts.ApplicationSet != nil {
		r.resolve(ctx, namespace, &facts.ApplicationSet.Template.Destination)
	}
	if facts.Project != nil {
		for i := range facts.Project.Destinations {
			r.resolve(ctx, namespace, &facts.Project.Destinations[i])
		}
	}
}

func controllerNamespace(object *unstructured.Unstructured) string {
	if namespace := crdfacts.Text(object.Object, "status", "controllerNamespace"); namespace != "" {
		return namespace
	}
	// Same-namespace installations (including older Argo CD versions) need no
	// controllerNamespace status field. Never search other installations.
	return object.GetNamespace()
}

func (r *Resolver) resolve(ctx context.Context, namespace string, destination *Destination) {
	if destination.Name != "" || destination.Server == "" || strings.ContainsAny(destination.Server, "*?{}[]!") {
		return
	}
	server := strings.TrimRight(destination.Server, "/")
	names := r.serverNames(ctx, namespace)
	name, registered := names[server]
	// Argo CD provides the local registration implicitly unless a Secret overrides it.
	if names != nil && !registered && server == localServer {
		name = inClusterName
	}
	destination.ResolvedName = name
}

// deploysLocally reports whether destination is the cluster that holds the
// Application, which this app reaches at apiServer. Anything uncertain (both
// fields set, unreadable registrations, ambiguous names) is not local.
func (r *Resolver) deploysLocally(ctx context.Context, namespace string, destination Destination, apiServer string) bool {
	switch {
	case destination.Server != "" && destination.Name != "":
		return false // Argo CD refuses a destination that sets both.
	case destination.Server != "":
		return isLocalServer(destination.Server, apiServer)
	case destination.Name != "":
		return namesLocalCluster(r.serverNames(ctx, namespace), destination.Name, apiServer)
	default:
		return false
	}
}

// isLocalServer reports whether Argo CD's server address is this cluster: its
// in-cluster address, or the address this app connects to, which Argo CD may
// register the cluster it runs in under.
func isLocalServer(server, apiServer string) bool {
	server = strings.TrimRight(server, "/")
	apiServer = strings.TrimRight(apiServer, "/")
	return server == localServer || (apiServer != "" && strings.EqualFold(server, apiServer))
}

// namesLocalCluster follows Argo CD's name lookup: the servers registered under
// name, or its own cluster for "in-cluster" when no registration claims that
// name (Argo CD's default with in-cluster enabled). Only a single match on a
// local server is local; ambiguous names and unreadable registrations are not.
func namesLocalCluster(names map[string]string, name, apiServer string) bool {
	if names == nil {
		return false
	}
	var servers []string
	for server, registered := range names {
		if registered == name {
			servers = append(servers, server)
		}
	}
	if len(servers) == 0 {
		return name == inClusterName
	}
	return len(servers) == 1 && isLocalServer(servers[0], apiServer)
}

// serverNames maps registered cluster servers to their names in one Argo CD
// namespace, read once per resolver. It is nil when the registrations are
// unavailable.
func (r *Resolver) serverNames(ctx context.Context, namespace string) map[string]string {
	if r.clusterID == "" || r.client == nil || namespace == "" || ctx.Err() != nil {
		return nil
	}
	return r.serverNamesByNamespace.get(namespace, func() map[string]string { return r.readNames(ctx, namespace) })
}

func (r *Resolver) readNames(ctx context.Context, namespace string) map[string]string {
	// Optional display enrichment must not hold up the resource request when
	// Secret access is unavailable. Failed reads are shared for this request too.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	secrets, err := r.client.Resource(corev1.SchemeGroupVersion.WithResource("secrets")).Namespace(namespace).List(ctx, metav1.ListOptions{LabelSelector: clusterSecretSelector})
	if err != nil {
		return nil
	}
	names := make(map[string]string)
	for i := range secrets.Items {
		server := strings.TrimRight(secretText(&secrets.Items[i], "server"), "/")
		name := secretText(&secrets.Items[i], "name")
		if server == "" || name == "" {
			continue
		}
		if previous, exists := names[server]; exists && previous != name {
			name = "" // Conflicting registrations must not pick an arbitrary name.
		}
		names[server] = name
	}
	return names
}

func secretText(secret *unstructured.Unstructured, key string) string {
	decoded, err := base64.StdEncoding.DecodeString(crdfacts.Text(secret.Object, "data", key))
	if err != nil {
		return ""
	}
	return string(decoded)
}

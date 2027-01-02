package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/refresh/ingest/ingesttest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// Check the selected graph, including indirect imports. Update staging and
// persistence can leak into a headless engine without importing Wails at all.
func TestHeadlessEngineBuildExcludesWails(t *testing.T) {
	const app = "github.com/luxury-yacht/app/"
	cmd := exec.Command("go", "list", "-deps", "-tags=headless", "-f", `{{.ImportPath}} {{join .Imports " "}}`, ".", app+"backend")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("headless dependency graph: %v\n%s", err, output)
	}
	for line := range strings.Lines(string(output)) {
		pkg, imports, _ := strings.Cut(line, " ")
		for dependency := range strings.FieldsSeq(imports) {
			if desktopDependency(dependency) {
				t.Errorf("headless import %s -> %s: put native and updater dependencies behind !headless", pkg, dependency)
			}
		}
	}
}

func desktopDependency(path string) bool {
	const app = "github.com/luxury-yacht/app/"
	for _, root := range []string{
		"github.com/wailsapp", app + "internal/appwindow", app + "internal/bootstrap",
		app + "backend/internal/appupdates", app + "internal/updatestate", app + "internal/updatetemp",
	} {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}

func TestCheckRejectsImplicitClusterSelection(t *testing.T) {
	for _, args := range [][2]string{{"", "kind-test"}, {"config", ""}} {
		if err := run(t.Context(), []string{"-kubeconfig", args[0], "-context", args[1]}, io.Discard); !errors.Is(err, errSelectionRequired) {
			t.Fatalf("missing path or context must fail before discovery: %v", err)
		}
	}
}

func TestCheckObservesLiveNamespaceChangeAndWaitsForTeardown(t *testing.T) {
	path, api := commandKubeconfig(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Create the namespace only once the command has read its initial list.
	// The command's second read must be triggered by a real watch update.
	first := &initialRead{done: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"-kubeconfig", path, "-context", "test", "-await-namespace", "created"}, first)
	}()
	select {
	case <-first.done:
		api.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "created"}})
	case err := <-done:
		t.Fatalf("ended before observing: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCheckRejectsCanceledStartup(t *testing.T) {
	isolateCheckEnvironment(t)
	home, config := os.Getenv("HOME"), os.Getenv("KUBECONFIG")
	defer func() {
		if os.Getenv("HOME") != home || os.Getenv("KUBECONFIG") != config {
			t.Error("canceled command changed the caller's profile or selected kubeconfig")
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, []string{"-kubeconfig", filepath.Join(t.TempDir(), "config"), "-context", "test"}, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestHeadlessCredentialHelper(t *testing.T) {
	if os.Getenv("LY_CHECK_TEST_HELPER") == "1" {
		fmt.Println(`{"apiVersion":"client.authentication.k8s.io/v1","kind":"ExecCredential","status":{"token":"fake-test-token"}}`)
		os.Exit(0)
	}
}

func TestCheckAuthenticatesWithConfiguredExecProvider(t *testing.T) {
	path, _ := commandKubeconfig(t)
	cfg, err := clientcmd.LoadFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AuthInfos["test"] = &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{
		Command: os.Args[0], Args: []string{"-test.run=^TestHeadlessCredentialHelper$"},
		APIVersion: "client.authentication.k8s.io/v1", InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
		Env: []clientcmdapi.ExecEnvVar{{Name: "LY_CHECK_TEST_HELPER", Value: "1"}},
	}}
	if err := clientcmd.WriteToFile(*cfg, path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := check(ctx, path, "test", "", io.Discard); err != nil {
		t.Fatal(err)
	}
}

func isolateCheckEnvironment(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA", "KUBECONFIG"} {
		t.Setenv(key, home)
	}
}

func commandKubeconfig(t *testing.T) (string, *ingesttest.APIServer) {
	t.Helper()
	isolateCheckEnvironment(t)
	api := ingesttest.NewAPIServer(t, corev1.SchemeGroupVersion.WithKind("Namespace"), corev1.SchemeGroupVersion.WithKind("Pod"))
	api.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fake-test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true}}`))
		case "/version":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"major":"1","minor":"30","gitVersion":"v1.30.0"}`))
		default:
			api.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "config")
	content := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: %s
    insecure-skip-tls-verify: true
contexts:
- name: test
  context:
    cluster: test
    user: test
current-context: test
users:
- name: test
  user:
    token: fake-test-token
`, server.URL)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, api
}

// initialRead signals the first progress report without sharing stdout with
// the command or matching its wording.
type initialRead struct {
	once sync.Once
	done chan struct{}
}

func (r *initialRead) Write(p []byte) (int, error) {
	r.once.Do(func() { close(r.done) })
	return len(p), nil
}

func TestCheckRejectsUnknownContextAndPreexistingNamespace(t *testing.T) {
	path, _ := commandKubeconfig(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := run(ctx, []string{"-kubeconfig", path, "-context", "other"}, io.Discard); err == nil {
		t.Fatal("silently fell back to the current context")
	}
	if err := run(ctx, []string{"-kubeconfig", path, "-context", "test", "-await-namespace", "default"}, io.Discard); err == nil || ctx.Err() != nil {
		t.Fatalf("expected an existing namespace to be rejected before waiting for changes: %v", err)
	}
}

func TestCheckCancelsWhileWaitingForLiveNamespace(t *testing.T) {
	path, _ := commandKubeconfig(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	first := &initialRead{done: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"-kubeconfig", path, "-context", "test", "-await-namespace", "pending"}, first)
	}()
	select {
	case <-first.done:
		cancel()
	case err := <-done:
		t.Fatalf("ended before initial read: %v", err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected active stream cancellation, got %v", err)
	}
}

func TestCheckHandlesHelpAndMalformedTimeoutBeforeOpeningProfile(t *testing.T) {
	if err := run(t.Context(), []string{"-h"}, io.Discard); err != nil {
		t.Fatalf("help requires no cluster selection: %v", err)
	}
	if err := run(t.Context(), []string{"-timeout", "bad-duration"}, io.Discard); err == nil || errors.Is(err, errSelectionRequired) {
		t.Fatalf("invalid timeout was not rejected during argument parsing: %v", err)
	}
}

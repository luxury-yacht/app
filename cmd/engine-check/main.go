// Command engine-check verifies the engine against one explicitly supplied
// Kubernetes context. Build with -tags=headless to exclude Wails entirely.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

var errSelectionRequired = errors.New("supply both -kubeconfig and -context")

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(parent context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("engine-check", flag.ContinueOnError)
	flags.SetOutput(output)
	path := flags.String("kubeconfig", "", "absolute or relative path to the test kubeconfig")
	name := flags.String("context", "", "exact context to select")
	namespace := flags.String("await-namespace", "", "wait for a new namespace with this name after the first read")
	timeout := flags.Duration("timeout", time.Minute, "deadline for opening the cluster and observing changes")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	ctx, cancel := context.WithTimeout(parent, *timeout)
	defer cancel()
	return check(ctx, *path, *name, *namespace, output)
}

func check(ctx context.Context, path, name, await string, output io.Writer) error {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(name) == "" {
		return errSelectionRequired
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	home, err := os.MkdirTemp("", "luxury-yacht-engine-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	engine, err := backend.OpenEngine(ctx, backend.EngineOptions{ProfileDir: home, KubeconfigPaths: []string{absolute}})
	if err != nil {
		return err
	}
	defer engine.Close()
	id, err := engine.SelectCluster(absolute, name)
	if err != nil {
		return err
	}
	scope := refresh.Scope{ClusterID: id, Selector: refresh.ClusterSelector()}
	return exercise(ctx, engine, scope, await, output)
}

func exercise(ctx context.Context, engine *backend.HeadlessEngine, scope refresh.Scope, await string, output io.Writer) error {
	sub, list, err := observe(ctx, engine, scope)
	if err != nil {
		return err
	}
	defer sub.Cancel()
	fmt.Fprintf(output, "Observing %d namespaces\n", len(list.Namespaces))
	if await != "" {
		if hasNamespace(list, await) {
			return errors.New("expected a new namespace, but it already exists")
		}
		if err := awaitNamespace(ctx, scope, sub, await); err != nil {
			return err
		}
		fmt.Fprintln(output, "Observed namespace creation")
	}
	engine.Close()
	select {
	case reason := <-sub.Drops:
		if reason != resourcestream.DropReasonClosed {
			return fmt.Errorf("unexpected stream retirement %q", reason)
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	if _, err := engine.ReadSnapshot(ctx, "namespaces", scope); err == nil {
		return errors.New("retired engine still serves namespace snapshots")
	}
	fmt.Fprintln(output, "Closed stream and retired engine")
	return nil
}

// Selection acknowledgement precedes generation publication. Subscribe first
// on every attempt so a change during the initial read is never lost.
func observe(ctx context.Context, queries *backend.HeadlessEngine, scope refresh.Scope) (*resourcestream.Subscription, snapshot.NamespaceSnapshot, error) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		sub, err := queries.WatchQuery(ctx, "namespaces", scope)
		if err == nil {
			var list snapshot.NamespaceSnapshot
			list, err = namespaces(ctx, sub, scope)
			if err == nil && len(list.Namespaces) > 0 {
				return sub, list, nil
			}
			sub.Cancel()
		}
		select {
		case <-ctx.Done():
			return nil, snapshot.NamespaceSnapshot{}, errors.Join(ctx.Err(), err)
		case <-tick.C:
		}
	}
}

func namespaces(ctx context.Context, sub *resourcestream.Subscription, scope refresh.Scope) (snapshot.NamespaceSnapshot, error) {
	var result *refresh.Snapshot
	select {
	case <-ctx.Done():
		return snapshot.NamespaceSnapshot{}, ctx.Err()
	case update, ok := <-sub.Updates:
		if !ok || update.ClusterID != scope.ClusterID || update.Domain != "namespaces" {
			return snapshot.NamespaceSnapshot{}, errors.New("namespace watch closed or unrelated result")
		}
		if update.ErrorDetails != nil {
			return snapshot.NamespaceSnapshot{}, errors.New(update.ErrorDetails.Message)
		}
		result = update.Result
		if result == nil {
			return snapshot.NamespaceSnapshot{}, errors.New("missing namespace result")
		}
	}
	return checkedNamespaces(scope.ClusterID, result)
}

func checkedNamespaces(clusterID string, result *refresh.Snapshot) (snapshot.NamespaceSnapshot, error) {
	list, ok := result.Payload.(snapshot.NamespaceSnapshot)
	if !ok {
		return snapshot.NamespaceSnapshot{}, fmt.Errorf("unexpected namespace payload %T", result.Payload)
	}
	for _, row := range list.Namespaces {
		ref := row.Ref
		if ref.ClusterID != clusterID || ref.Group != "" || ref.Version != "v1" || ref.Kind != "Namespace" || ref.Name == "" {
			return snapshot.NamespaceSnapshot{}, errors.New("incomplete or cross-cluster namespace reference")
		}
	}
	return list, nil
}

func hasNamespace(list snapshot.NamespaceSnapshot, name string) bool {
	for _, row := range list.Namespaces {
		if row.Ref.Name == name {
			return true
		}
	}
	return false
}

func awaitNamespace(ctx context.Context, scope refresh.Scope, sub *resourcestream.Subscription, name string) error {
	for {
		list, err := namespaces(ctx, sub, scope)
		if err != nil {
			return err
		}
		if hasNamespace(list, name) {
			return nil
		}
	}
}

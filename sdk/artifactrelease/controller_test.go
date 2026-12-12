package artifactrelease_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viant/authz"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly-studio/schema"
	sdkrelease "github.com/viant/datly-studio/sdk/artifactrelease"
	releasevalue "github.com/viant/datly-studio/sdk/artifactrelease/value"
	"github.com/viant/forge/backend/artifactcohort"
	contract "github.com/viant/forge/backend/artifactrelease"
	_ "modernc.org/sqlite"
)

type audienceRoleKey struct{}

func TestControllerPublishesExactBundleAndRollsBackWithoutRecompiling(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	if err = schema.ApplySQLite(ctx, db, "studio"); err != nil {
		t.Fatal(err)
	}
	scope := releasevalue.Scope{Tenant: "storage", Account: "account", Workspace: "workspace", Namespace: "demo"}
	store, err := datatest.NativeReleaseStore(t, db, scope, "verified-editor")
	if err != nil {
		t.Fatal(err)
	}
	publisher := artifactcohort.NewPublisher()
	if _, err = publisher.ReplaceCatalog(ctx, nil, nil, 0); err != nil {
		t.Fatal(err)
	}
	resource := authz.Resource{Tenant: "storage", Kind: "policy", ID: "operators", Version: "logical"}
	ref := authz.NamedReference{Resource: resource, Revision: 1}
	doc := authz.Document{Resource: resource, Revision: 1, Policies: map[string]authz.Policy{authz.NamedDefinitionAction: {Mode: "definition", Definition: &authz.NamedDefinition{DisplayName: "Operators", Policies: map[string]authz.Policy{
		"describe": {Mode: "protected", Rule: &authz.Rule{Kind: "role", Value: "operator"}},
		"execute":  {Mode: "protected", Rule: &authz.Rule{Kind: "role", Value: "operator"}},
	}}}}}
	prepared := 0
	restored := 0
	allowPublish := true
	revokeDuringPrepare := false
	policyHeadRevision := int64(1)
	notifications := 0
	var candidateHook func() error
	var candidateItems []contract.Candidate
	verifiedScope := scope
	rootAvailable := true
	var unavailable artifactcohort.RootRef
	metadataChecks := 0
	makeArtifacts := func(refs []artifactcohort.RootRef) []*artifactcohort.Artifact {
		result := make([]*artifactcohort.Artifact, 0, len(refs))
		for _, root := range refs {
			body := json.RawMessage(`{"version":1}`)
			if root.Version == 2 {
				body = json.RawMessage(`{"version":2}`)
			}
			result = append(result, &artifactcohort.Artifact{Root: root, Payload: body})
		}
		return result
	}
	config := sdkrelease.ControllerConfig{
		Scope: scope, ProjectionTenant: "issuer", Store: store, Publisher: publisher,
		VerifyScope: func(context.Context) (releasevalue.Scope, error) { return verifiedScope, nil },
		Authorize: func(_ context.Context, action string) error {
			if action == "publish" && !allowPublish {
				return errors.New("editor revoked")
			}
			if action == "publish" || action == "promote" || action == "list" || action == "history" || action == "candidates" || action == "use" {
				return nil
			}
			return errors.New("denied")
		},
		Candidates: func(context.Context) ([]contract.Candidate, error) {
			if candidateHook != nil {
				if err := candidateHook(); err != nil {
					return nil, err
				}
			}
			return append([]contract.Candidate(nil), candidateItems...), nil
		},
		Prepare: func(_ context.Context, refs []artifactcohort.RootRef) ([]*artifactcohort.Artifact, error) {
			prepared++
			if revokeDuringPrepare {
				allowPublish = false
			}
			return makeArtifacts(refs), nil
		},
		CompileBindings: func(context.Context, contract.Bundle, []*artifactcohort.Artifact) ([]releasevalue.ComponentBinding, error) {
			return nil, nil
		},
		RestoreArtifacts: func(_ context.Context, refs []artifactcohort.RootRef) ([]*artifactcohort.Artifact, error) {
			restored++
			return makeArtifacts(refs), nil
		},
		AvailableRoot: func(_ context.Context, r artifactcohort.RootRef) error {
			metadataChecks++
			if !rootAvailable || r == unavailable {
				return artifactcohort.ErrDenied
			}
			return nil
		},
		ValidateArtifact: func(context.Context, *artifactcohort.Artifact) error { return nil },
		NamedDocuments: func(context.Context, []authz.NamedReference) ([]authz.Document, error) {
			return []authz.Document{doc}, nil
		},
		Fence: func(_ context.Context, deps []authz.NamedDependency) error {
			metadataChecks++
			for _, dep := range deps {
				if dep.Revision != policyHeadRevision {
					return contract.ErrConflict
				}
			}
			return nil
		},
		AdmitAudience: func(ctx context.Context, _ contract.Channel, _ authz.NamedReference) (bool, error) {
			role, _ := ctx.Value(audienceRoleKey{}).(string)
			return role == doc.Policies[authz.NamedDefinitionAction].Definition.Policies["execute"].Rule.Value, nil
		},
		Notify: func(context.Context) { notifications++ },
	}
	controller, err := sdkrelease.NewController(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = controller.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	t.Run("empty management collections are JSON arrays", func(t *testing.T) {
		listed, listErr := controller.List(ctx, contract.ListInput{Namespace: "demo"})
		candidates, candidateErr := controller.Candidates(ctx, contract.CandidatesInput{Namespace: "demo"})
		history, historyErr := controller.History(ctx, contract.HistoryInput{Namespace: "demo", Name: "main"})
		for _, item := range []struct {
			field string
			value any
			err   error
		}{{"channels", listed, listErr}, {"artifacts", candidates, candidateErr}, {"entries", history, historyErr}} {
			if item.err != nil {
				t.Fatalf("%s: %v", item.field, item.err)
			}
			raw, marshalErr := json.Marshal(item.value)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			var wire map[string]json.RawMessage
			if err := json.Unmarshal(raw, &wire); err != nil {
				t.Fatal(err)
			}
			if string(wire[item.field]) != "[]" {
				t.Errorf("empty %s must be an array for the release editor, got %s", item.field, raw)
			}
		}
	})
	t.Run("producer candidates can reenter release gate with concurrent reads", func(t *testing.T) {
		entered := make(chan struct{}, 2)
		continueCalls := make(chan struct{})
		candidateHook = func() error {
			entered <- struct{}{}
			<-continueCalls
			if err := controller.Gate().Read(func() error { return nil }); err != nil {
				return err
			}
			return controller.Gate().Update(func() error { return nil })
		}
		defer func() { candidateHook = nil }()
		completed := make(chan error, 3)
		for i := 0; i < 2; i++ {
			go func() {
				_, callErr := controller.Candidates(ctx, contract.CandidatesInput{Namespace: "demo"})
				completed <- callErr
			}()
		}
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		for i := 0; i < 2; i++ {
			select {
			case <-entered:
			case <-deadline.C:
				t.Fatal("two producer candidate callbacks did not enter concurrently")
			}
		}
		go func() {
			_, callErr := controller.History(ctx, contract.HistoryInput{Namespace: "demo", Name: "main"})
			completed <- callErr
		}()
		close(continueCalls)
		for i := 0; i < 3; i++ {
			select {
			case callErr := <-completed:
				if callErr != nil {
					t.Fatal(callErr)
				}
			case <-deadline.C:
				t.Fatal("nested release admission blocked candidates/history behind a gate writer")
			}
		}
	})
	root := func(version uint64) artifactcohort.RootRef {
		body := json.RawMessage(`{"version":1}`)
		if version == 2 {
			body = json.RawMessage(`{"version":2}`)
		}
		return artifactcohort.RootRef{URI: "window://demo/home", Kind: "window", Version: version, Hash: artifactcohort.Hash(body)}
	}
	first, err := controller.Publish(ctx, contract.PublishInput{Namespace: "demo", Name: "main", Description: "Main", Policies: []authz.NamedReference{ref}, Roots: []artifactcohort.RootRef{root(1)}, ExpectedRevision: 0})
	if err != nil || !first.Activated || first.Channel.Revision != 1 {
		t.Fatalf("first publish: %+v %v", first, err)
	}
	firstSnapshot, err := controller.ActiveSnapshot(ctx)
	if err != nil || len(firstSnapshot.Selections) != 1 || firstSnapshot.Selections[0].Bundle.Hash != first.Bundle.Hash {
		t.Fatalf("active selection: %+v %v", firstSnapshot, err)
	}
	t.Run("serving snapshot never rechecks published metadata", func(t *testing.T) {
		before := metadataChecks
		selected, err := controller.ResourceSelections(ctx, root(1).URI)
		if err != nil || len(selected) != 1 || selected[0].Root != root(1) {
			t.Fatalf("exact resource lookup: %v %v", selected, err)
		}
		selected[0].Channel.Policies[0].Revision = 999
		again, err := controller.ResourceSelections(ctx, root(1).URI)
		if err != nil || again[0].Channel.Policies[0].Revision != 1 {
			t.Fatalf("caller changed indexed audience: %v %v", again, err)
		}
		missing, err := controller.ResourceSelections(ctx, "window://demo/missing")
		if err != nil || len(missing) != 0 {
			t.Fatalf("missing resource lookup: %v %v", missing, err)
		}
		for i := 0; i < 10; i++ {
			snapshot, err := controller.ActiveSnapshot(ctx)
			if err != nil || len(snapshot.Selections) != 1 {
				t.Fatalf("prepared snapshot: %v %v", snapshot, err)
			}
		}
		detached, err := controller.ActiveSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		detached.Selections[0].Bundle.Roots[0].URI = "window://demo/tampered"
		unchanged, err := controller.ActiveSnapshot(ctx)
		if err != nil || unchanged.Selections[0].Bundle.Roots[0] != root(1) {
			t.Fatalf("caller mutated prepared state: %v %v", unchanged, err)
		}
		if metadataChecks != before {
			t.Fatalf("serving performed %d root/policy storage checks; expected zero after publication", metadataChecks-before)
		}
	})
	projected, err := publisher.Snapshot()
	if err != nil || projected.Cohorts[0].Tenant != "issuer" || projected.Policies[0].Resource.Tenant != "issuer" || firstSnapshot.Selections[0].Channel.Key.Tenant != "storage" || firstSnapshot.Selections[0].Dependencies[0].Resource.Tenant != "storage" {
		t.Fatalf("projection mutated storage authority: %+v %v", projected, err)
	}
	t.Run("candidate inventory survives unrelated release generation change", func(t *testing.T) {
		candidateItems = []contract.Candidate{{Root: root(1)}}
		before := publisher.Generation()
		candidateHook = func() error {
			return controller.Gate().Update(func() error {
				current, readErr := publisher.Snapshot()
				if readErr != nil {
					return readErr
				}
				other := current.Cohorts[0]
				other.Name += "-unrelated"
				if _, readErr = publisher.ReplaceCatalog(ctx, current.Policies, append(append([]artifactcohort.Cohort(nil), current.Cohorts...), other), current.Generation); readErr != nil {
					return readErr
				}
				updated, readErr := publisher.Snapshot()
				if readErr != nil {
					return readErr
				}
				_, readErr = publisher.ReplaceCatalog(ctx, current.Policies, current.Cohorts, updated.Generation)
				return readErr
			})
		}
		defer func() { candidateHook, candidateItems = nil, nil }()
		found, readErr := controller.Candidates(ctx, contract.CandidatesInput{Namespace: "demo"})
		if readErr != nil || len(found.Artifacts) != 1 || found.Artifacts[0].Root != root(1) || publisher.Generation() <= before {
			t.Fatalf("unrelated channel generation rejected stable published candidate: %+v %v", found, readErr)
		}
	})
	t.Run("candidate callback failure and changed verified scope fail closed", func(t *testing.T) {
		candidateItems = []contract.Candidate{{Root: root(1)}}
		defer func() { candidateHook, candidateItems, verifiedScope = nil, nil, scope }()
		unavailable := errors.New("producer inventory unavailable")
		candidateHook = func() error { return unavailable }
		if found, readErr := controller.Candidates(ctx, contract.CandidatesInput{Namespace: "demo"}); !errors.Is(readErr, unavailable) || len(found.Artifacts) != 0 {
			t.Fatalf("producer callback error was hidden: %+v %v", found, readErr)
		}
		candidateHook = func() error {
			verifiedScope.Account = "other-account"
			return nil
		}
		if found, readErr := controller.Candidates(ctx, contract.CandidatesInput{Namespace: "demo"}); !errors.Is(readErr, contract.ErrInvalid) || len(found.Artifacts) != 0 {
			t.Fatalf("changed verified scope released candidate metadata: %+v %v", found, readErr)
		}
		verifiedScope = scope
		callCtx, cancel := context.WithCancel(ctx)
		candidateHook = func() error { cancel(); return nil }
		if found, readErr := controller.Candidates(callCtx, contract.CandidatesInput{Namespace: "demo"}); !errors.Is(readErr, context.Canceled) || len(found.Artifacts) != 0 {
			t.Fatalf("cancelled callback released candidate metadata: %+v %v", found, readErr)
		}
	})
	operator := context.WithValue(ctx, audienceRoleKey{}, "operator")
	if _, err = controller.AdmitRoot(ctx, root(1)); err == nil {
		t.Fatal("unassigned actor admitted")
	}
	admittedHash, err := controller.AdmitRoot(operator, root(1))
	if err != nil || admittedHash != firstSnapshot.ManifestHash {
		t.Fatalf("operator admission: %s %v", admittedHash, err)
	}
	second, err := controller.Publish(ctx, contract.PublishInput{Namespace: "demo", Name: "main", Description: "Main", Policies: []authz.NamedReference{ref}, Roots: []artifactcohort.RootRef{root(2)}, ExpectedRevision: 1})
	if err != nil || !second.Activated || second.Channel.Revision != 2 || prepared != 2 {
		t.Fatalf("second publish: %+v %v prepares=%d", second, err, prepared)
	}
	if err = controller.FenceSnapshot(ctx, firstSnapshot.ManifestHash); !errors.Is(err, contract.ErrConflict) {
		t.Fatalf("stale business release not fenced: %v", err)
	}
	if err = controller.FenceRoot(operator, root(1), admittedHash); !errors.Is(err, contract.ErrConflict) {
		t.Fatalf("stale root result not fenced: %v", err)
	}
	manifest, err := publisher.Snapshot()
	if err != nil || len(manifest.Cohorts) != 1 || len(manifest.Cohorts[0].Roots) != 1 || manifest.Cohorts[0].Roots[0] != root(2) {
		t.Fatalf("second revision not selected: %+v %v", manifest.Cohorts, err)
	}
	rollback, err := controller.Promote(ctx, contract.PromoteInput{Namespace: "demo", Name: "main", BundleHash: first.Bundle.Hash, ExpectedRevision: 2})
	if err != nil || rollback.Channel.Revision != 3 || prepared != 2 {
		t.Fatalf("rollback rebuilt source: %+v %v prepares=%d", rollback, err, prepared)
	}
	manifest, err = publisher.Snapshot()
	if err != nil || manifest.Cohorts[0].Roots[0] != root(1) {
		t.Fatalf("rollback did not select exact retained revision: %+v %v", manifest.Cohorts, err)
	}
	listed, err := controller.List(ctx, contract.ListInput{Namespace: "demo"})
	if err != nil || len(listed.Channels) != 1 || listed.Channels[0].Channel.Revision != 3 {
		t.Fatalf("list: %+v %v", listed, err)
	}
	if listed.Channels[0].Bundle == nil || len(listed.Channels[0].Bundle.Roots) != 1 || listed.Channels[0].Bundle.Roots[0] != root(1) || !listed.Channels[0].Activated {
		t.Fatalf("active list omitted selected bundle: %+v", listed.Channels[0])
	}
	policyHeadRevision = 2
	if _, err = controller.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	stale, err := controller.ActiveSnapshot(ctx)
	if err != nil || len(stale.Selections) != 0 {
		t.Fatalf("stale named policy head admitted: %+v %v", stale, err)
	}
	policyHeadRevision = 1
	history, err := controller.History(ctx, contract.HistoryInput{Namespace: "demo", Name: "main"})
	if err != nil || len(history.Entries) != 3 {
		t.Fatalf("history: %+v %v", history, err)
	}
	revokeDuringPrepare = true
	if _, err = controller.Publish(ctx, contract.PublishInput{Namespace: "demo", Name: "main", Description: "Unauthorized", Policies: []authz.NamedReference{ref}, Roots: []artifactcohort.RootRef{root(2)}, ExpectedRevision: 3}); err == nil {
		t.Fatal("revoked editor activated after long preparation")
	}
	committed, err := store.Channel(ctx, rollback.Channel.Key)
	if err != nil || committed.Revision != 3 || committed.ActiveBundleHash != first.Bundle.Hash {
		t.Fatalf("revoked operation changed active channel: %+v %v", committed, err)
	}
	pending, err := store.Pending(ctx)
	if err != nil || len(pending) != 0 {
		t.Fatalf("revoked operation staged durable intent: %+v %v", pending, err)
	}
	if restored != 0 {
		t.Fatalf("warm producer reloaded bytes unnecessarily: %d", restored)
	}
	// A fresh process starts with no retained versions. It restores the exact
	// active bundle from producer persistence without recompiling source.
	freshPublisher := artifactcohort.NewPublisher()
	if _, err = freshPublisher.ReplaceCatalog(ctx, nil, nil, 0); err != nil {
		t.Fatal(err)
	}
	restarted, err := sdkrelease.NewController(sdkrelease.ControllerConfig{
		Scope: scope, ProjectionTenant: "issuer", Store: store, Publisher: freshPublisher,
		VerifyScope: func(context.Context) (releasevalue.Scope, error) { return scope, nil },
		Authorize:   func(context.Context, string) error { return nil },
		Candidates:  func(context.Context) ([]contract.Candidate, error) { return nil, nil },
		Prepare: func(context.Context, []artifactcohort.RootRef) ([]*artifactcohort.Artifact, error) {
			t.Fatal("recovery recompiled user source")
			return nil, nil
		},
		CompileBindings: func(context.Context, contract.Bundle, []*artifactcohort.Artifact) ([]releasevalue.ComponentBinding, error) {
			return nil, nil
		},
		RestoreArtifacts: func(_ context.Context, refs []artifactcohort.RootRef) ([]*artifactcohort.Artifact, error) {
			restored++
			return makeArtifacts(refs), nil
		},
		AvailableRoot: func(context.Context, artifactcohort.RootRef) error {
			if !rootAvailable {
				return artifactcohort.ErrDenied
			}
			return nil
		},
		ValidateArtifact: func(context.Context, *artifactcohort.Artifact) error { return nil },
		NamedDocuments: func(context.Context, []authz.NamedReference) ([]authz.Document, error) {
			return []authz.Document{doc}, nil
		},
		Fence: func(context.Context, []authz.NamedDependency) error { return nil },
		AdmitAudience: func(ctx context.Context, _ contract.Channel, _ authz.NamedReference) (bool, error) {
			role, _ := ctx.Value(audienceRoleKey{}).(string)
			return role == "operator", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = restarted.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if restored != 1 || prepared != 3 {
		t.Fatalf("restart hydration restored=%d compiled=%d", restored, prepared)
	}
	got, err := restarted.ActiveSnapshot(ctx)
	if err != nil || len(got.Selections) != 1 || got.Selections[0].Bundle.Hash != first.Bundle.Hash {
		t.Fatalf("restart selection: %+v %v", got, err)
	}
	rootAvailable = false
	if _, err = controller.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if denied, readErr := controller.ActiveSnapshot(ctx); readErr != nil || len(denied.Selections) != 0 {
		t.Fatalf("archived root served locally: %+v %v", denied, readErr)
	}
	if err = restarted.Recover(ctx); err != nil {
		t.Fatalf("archive restart recovery: %v", err)
	}
	if denied, readErr := restarted.ActiveSnapshot(ctx); readErr != nil || len(denied.Selections) != 0 {
		t.Fatalf("archived root restored after restart: %+v %v", denied, readErr)
	}
	rootAvailable = true
	if err = restarted.Recover(ctx); err != nil {
		t.Fatalf("reactivated source recovery: %v", err)
	}
	doc.Revision = 2
	definition := doc.Policies[authz.NamedDefinitionAction].Definition
	definition.Policies["describe"] = authz.Policy{Mode: "protected", Rule: &authz.Rule{Kind: "role", Value: "viewer"}}
	definition.Policies["execute"] = authz.Policy{Mode: "protected", Rule: &authz.Rule{Kind: "role", Value: "viewer"}}
	policyHeadRevision = 2
	priorPrepared, priorRestored, priorNotifications := prepared, restored, notifications
	if err = controller.RefreshPolicies(ctx, resource); err != nil {
		t.Fatal(err)
	}
	updated, err := store.Channel(ctx, first.Channel.Key)
	if err != nil || updated.Revision != 4 || updated.ActiveBundleHash != first.Bundle.Hash || prepared != priorPrepared || restored != priorRestored || notifications != priorNotifications+1 {
		t.Fatalf("policy refresh rebuilt bytes or missed activation channel=%+v err=%v prepared=%d restored=%d notified=%d", updated, err, prepared, restored, notifications)
	}
	if _, err = controller.AdmitRoot(operator, root(1)); err == nil {
		t.Fatal("old recipient survived policy update")
	}
	viewer := context.WithValue(ctx, audienceRoleKey{}, "viewer")
	if _, err = controller.AdmitRoot(viewer, root(1)); err != nil {
		t.Fatalf("new recipient not admitted: %v", err)
	}
	// A subsequently archived named policy removes only this cohort and keeps
	// the old bundle bytes retained for a future authorized revision.
	definition.Archived = true
	doc.Revision = 3
	policyHeadRevision = 3
	if err = controller.RefreshPolicies(ctx, resource); err == nil {
		t.Fatal("archived head was accepted")
	}
	withdrawn, err := controller.ActiveSnapshot(ctx)
	if err != nil || len(withdrawn.Selections) != 0 || notifications != priorNotifications+2 {
		t.Fatalf("invalid policy remained visible: %+v %v notified=%d", withdrawn, err, notifications)
	}
	if err = restarted.Recover(ctx); err != nil {
		t.Fatalf("restart restored archived policy: %v", err)
	}
	withdrawn, err = restarted.ActiveSnapshot(ctx)
	if err != nil || len(withdrawn.Selections) != 0 {
		t.Fatalf("fresh Publisher resurrected archived recipient: %+v %v", withdrawn, err)
	}
	t.Run("first namespace activation withdraws workspace cohorts", func(t *testing.T) {
		allowPublish, revokeDuringPrepare = true, false
		legacyInput := contract.PublishInput{Namespace: "demo", Name: "bounded", Public: true, Roots: []artifactcohort.RootRef{root(1)}}
		globalOnly := root(1)
		globalOnly.URI = "window://demo/global-only"
		legacyInput.Roots = append(legacyInput.Roots, globalOnly)
		legacy, err := controller.Publish(ctx, legacyInput)
		require.NoError(t, err)
		// A different namespace in the same workspace keeps its global release.
		otherScope := scope
		otherScope.Namespace = "other"
		otherStore, err := datatest.NativeReleaseStore(t, db, otherScope, "verified-editor")
		require.NoError(t, err)
		otherConfig := config
		otherConfig.Store, otherConfig.Scope = otherStore, otherScope
		otherConfig.VerifyScope = func(context.Context) (releasevalue.Scope, error) { return otherScope, nil }
		other, err := sdkrelease.NewController(otherConfig)
		require.NoError(t, err)
		require.NoError(t, other.Recover(ctx))
		otherRoot := root(1)
		otherRoot.URI = "window://other/home"
		_, err = other.Publish(ctx, contract.PublishInput{Namespace: "other", Name: "bounded", Public: true, Roots: []artifactcohort.RootRef{otherRoot}})
		require.NoError(t, err)
		localInput := legacyInput
		localInput.Scope = contract.ScopeNamespace
		localInput.Roots = []artifactcohort.RootRef{root(2)}
		_, err = publisher.FetchPublic(artifactcohort.FetchInput{Tenant: "issuer", Root: globalOnly})
		require.NoError(t, err)
		require.NoError(t, restarted.Recover(ctx))
		localKey := legacy.Channel.Key
		localKey.Scope = contract.ScopeNamespace
		draft, err := contract.NewPublicChannel(localKey, "")
		require.NoError(t, err)
		require.NoError(t, store.NamespaceReleaseStore().CreateChannel(ctx, draft))
		_, err = controller.SyncOnce(ctx)
		require.NoError(t, err)
		_, err = publisher.FetchPublic(artifactcohort.FetchInput{Tenant: "issuer", Root: globalOnly})
		require.NoError(t, err)
		revokeDuringPrepare = true
		_, err = controller.Publish(ctx, localInput)
		require.Error(t, err)
		allowPublish, revokeDuringPrepare = true, false
		_, err = publisher.FetchPublic(artifactcohort.FetchInput{Tenant: "issuer", Root: globalOnly})
		require.NoError(t, err)
		local, err := controller.Publish(ctx, localInput)
		require.NoError(t, err)
		require.Empty(t, legacy.Channel.Key.Scope)
		require.Equal(t, contract.ScopeNamespace, local.Channel.Key.Scope)
		require.NotEqual(t, contract.ReleasePublicCohortName(legacy.Channel.Key), contract.ReleasePublicCohortName(local.Channel.Key))
		var physicalScopes int
		require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(DISTINCT scope_id) FROM artifact_release_channels WHERE name = ? AND scope_id IN (?, ?)", legacyInput.Name, scope.ID(), scope.NamespaceChannelID()).Scan(&physicalScopes))
		require.Equal(t, 2, physicalScopes)
		for _, tc := range []struct{ scope, hash string }{{"", local.Bundle.Hash}, {contract.ScopeGlobal, legacy.Bundle.Hash}, {contract.ScopeNamespace, local.Bundle.Hash}} {
			list, err := controller.List(ctx, contract.ListInput{Namespace: "demo", Scope: tc.scope})
			require.NoError(t, err)
			var matches []string
			for _, row := range list.Channels {
				if row.Channel.Key.Name == legacyInput.Name {
					matches = append(matches, row.Channel.ActiveBundleHash)
				}
			}
			if tc.scope != contract.ScopeGlobal {
				require.Equal(t, []string{tc.hash}, matches)
			} else {
				require.Empty(t, matches)
			}
			history, err := controller.History(ctx, contract.HistoryInput{Namespace: "demo", Name: legacyInput.Name, Scope: tc.scope})
			require.NoError(t, err)
			require.Len(t, history.Entries, 1)
			require.Equal(t, tc.hash, history.Entries[0].BundleHash)
		}
		_, err = controller.Promote(ctx, contract.PromoteInput{Namespace: "demo", Name: legacyInput.Name, BundleHash: legacy.Bundle.Hash, ExpectedRevision: 1, Scope: contract.ScopeNamespace})
		require.Error(t, err, "the local channel cannot promote a bundle stored only in the workspace family")
		checkLocal := func(c *sdkrelease.Controller) {
			t.Helper()
			snapshot, err := c.ActiveSnapshot(ctx)
			require.NoError(t, err)
			require.Len(t, snapshot.Selections, 1)
			require.Equal(t, local.Channel.Key, snapshot.Selections[0].Channel.Key)
			for _, excluded := range legacy.Bundle.Roots {
				_, err := c.AdmitRoot(ctx, excluded)
				require.Error(t, err)
				_, err = c.Publisher().FetchPublic(artifactcohort.FetchInput{Tenant: "issuer", Root: excluded})
				require.Error(t, err)
			}
			_, err = c.Publisher().FetchPublic(artifactcohort.FetchInput{Tenant: "issuer", Root: root(2)})
			require.NoError(t, err)
		}
		checkLocal(controller)
		_, err = publisher.FetchPublic(artifactcohort.FetchInput{Tenant: "issuer", Root: otherRoot})
		require.NoError(t, err)
		_, err = restarted.SyncOnce(ctx)
		require.NoError(t, err)
		checkLocal(restarted)
		require.NoError(t, restarted.Recover(ctx))
		checkLocal(restarted)
		_, err = controller.Promote(ctx, contract.PromoteInput{Namespace: "demo", Name: legacyInput.Name, ExpectedRevision: legacy.Channel.Revision, BundleHash: legacy.Bundle.Hash})
		require.ErrorIs(t, err, contract.ErrConflict)
		var required *sdkrelease.NamespaceReleaseRequired
		require.ErrorAs(t, err, &required)
		require.Equal(t, "demo", required.Namespace)
		unavailable = root(2)
		_, err = controller.SyncOnce(ctx)
		require.NoError(t, err)
		roots, err := controller.ActiveRoots(ctx)
		require.NoError(t, err)
		require.Empty(t, roots)
		unavailable = artifactcohort.RootRef{}
		_, err = controller.SyncOnce(ctx)
		require.NoError(t, err)
		checkLocal(controller)
		// Crash after staging a namespace-local update to the same bundle. A
		// delayed worker from the global family cannot acknowledge this intent.
		localStore := store.NamespaceReleaseStore()
		next, err := contract.PreparePromotion(local.Channel, local.Channel.Revision, *local.Bundle)
		require.NoError(t, err)
		id, err := localStore.StageRevisionWithBindingsAndDependencies(ctx, local.Channel, next, *local.Bundle, nil, nil)
		require.NoError(t, err)
		require.Error(t, store.CompleteRevision(ctx, legacy.Channel.Key, legacy.Channel.Revision, id))
		require.NoError(t, restarted.Recover(ctx))
		recovered, err := localStore.Channel(ctx, local.Channel.Key)
		require.NoError(t, err)
		require.Equal(t, next, recovered)
		unchanged, err := store.Channel(ctx, legacy.Channel.Key)
		require.NoError(t, err)
		require.Equal(t, legacy.Channel, unchanged)

		// Restrict the local channel. Losing its audience must not reveal
		// the old public version of the same resource.
		definition.Archived = false
		localInput.Public = false
		localInput.Policies = []authz.NamedReference{{Resource: resource, Revision: doc.Revision}}
		localInput.ExpectedRevision = recovered.Revision
		_, err = controller.Publish(ctx, localInput)
		require.NoError(t, err)
		_, err = controller.AdmitRoot(viewer, root(2))
		require.NoError(t, err)
		_, err = controller.AdmitRoot(operator, root(2))
		require.Error(t, err)
		_, err = controller.AdmitRoot(operator, root(1))
		require.Error(t, err)
		_, err = publisher.FetchPublic(artifactcohort.FetchInput{Tenant: "issuer", Root: globalOnly})
		require.Error(t, err)
	})

}

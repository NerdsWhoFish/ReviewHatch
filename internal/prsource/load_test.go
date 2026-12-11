package prsource

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

const sampleURL = "https://github.com/owner/project/pull/41"
const sampleAPI = "/repos/owner/project"
const samplePull = sampleAPI + "/pulls/41"

func repeatedSHA(character string) string { return strings.Repeat(character, 40) }

func sourceClient(t *testing.T, handler http.HandlerFunc, token string) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := New(func(context.Context) (string, error) { return token, nil }, nil)
	client.baseURL = srv.URL
	return client
}

func respondJSON(t *testing.T, w http.ResponseWriter, data any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		t.Error(err)
	}
}

func fixtureRepository(id int64, owner, repo string, private bool) repository {
	r := repository{ID: id, Name: repo, Private: private}
	r.Owner.Login = owner
	return r
}

func fixtureMetadata(count int, private bool) pullMetadata {
	return pullMetadata{
		Number: 41, Title: "Fixture PR", ChangedFiles: count,
		Base: pullEndpoint{SHA: repeatedSHA("a"), Repo: fixtureRepository(200, "owner", "project", private)},
		Head: pullEndpoint{SHA: repeatedSHA("b"), Repo: fixtureRepository(201, "contributor", "fork", private)},
	}
}

func TestParseCanonicalGitHubPullURL(t *testing.T) {
	ref, err := Parse("https://github.com/Owner/Project/pull/41/")
	if err != nil || ref != (Ref{Owner: "owner", Repo: "project", Number: 41}) {
		t.Fatalf("got %+v, %v", ref, err)
	}
	for _, invalid := range []string{
		"http://github.com/owner/project/pull/41",
		"https://github.com.example.org/owner/project/pull/41",
		"https://github.com:443/owner/project/pull/41",
		"https://user@github.com/owner/project/pull/41",
		"https://github.com/owner/%70roject/pull/41",
		"https://github.com/owner/../pull/41",
		"https://github.com/owner/project/issues/41",
		"https://github.com/owner/project/pull/0",
		"https://github.com/owner/project/pull/41/files",
	} {
		if _, err := Parse(invalid); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("expected invalid PR URL for %s, got %v", invalid, err)
		}
	}
}

func TestLoadForkWithPaginatedExactGitObjects(t *testing.T) {
	meta := fixtureMetadata(3, false)
	mergeBase, beforeRoot, afterRoot := repeatedSHA("c"), repeatedSHA("d"), repeatedSHA("e")
	oldBlob, newBlob, deletedBlob, symlinkBlob := repeatedSHA("f"), repeatedSHA("0"), repeatedSHA("1"), repeatedSHA("2")
	forkAPI := "/repos/contributor/fork"
	recorder := tracetest.NewSpanRecorder()
	client := sourceClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			t.Errorf("expected anonymous GET at %s", r.URL.Path)
		}
		switch r.URL.Path {
		case samplePull:
			respondJSON(t, w, meta)
		case sampleAPI + "/compare/" + meta.Base.SHA + "..." + meta.Head.SHA:
			w.WriteHeader(http.StatusNotFound)
		case sampleAPI + "/compare/" + meta.Base.SHA + "...contributor:" + meta.Head.SHA:
			respondJSON(t, w, map[string]any{"merge_base_commit": map[string]string{"sha": mergeBase}})
		case samplePull + "/files":
			if r.URL.Query().Get("page") == "1" {
				w.Header().Set("Link", `<https://api.github.com/page/2>; rel="next"`)
				respondJSON(t, w, []manifestFile{{Path: "new.go", Previous: "old.go", Status: "renamed", SHA: newBlob}})
				return
			}
			respondJSON(t, w, []manifestFile{
				{Path: "deleted.txt", Status: "removed", SHA: deletedBlob},
				{Path: "symlink.txt", Status: "added", SHA: symlinkBlob},
			})
		case sampleAPI + "/git/commits/" + mergeBase:
			respondJSON(t, w, map[string]any{"sha": mergeBase, "tree": map[string]string{"sha": beforeRoot}})
		case forkAPI + "/git/commits/" + meta.Head.SHA:
			respondJSON(t, w, map[string]any{"sha": meta.Head.SHA, "tree": map[string]string{"sha": afterRoot}})
		case sampleAPI + "/git/trees/" + beforeRoot:
			respondJSON(t, w, map[string]any{"sha": beforeRoot, "tree": []treeEntry{
				{Path: "old.go", SHA: oldBlob, Mode: "100644", Type: "blob", Size: 3},
				{Path: "deleted.txt", SHA: deletedBlob, Mode: "100644", Type: "blob", Size: 4},
			}})
		case forkAPI + "/git/trees/" + afterRoot:
			respondJSON(t, w, map[string]any{"sha": afterRoot, "tree": []treeEntry{
				{Path: "new.go", SHA: newBlob, Mode: "100755", Type: "blob", Size: 3},
				{Path: "symlink.txt", SHA: symlinkBlob, Mode: "120000", Type: "blob", Size: 4},
			}})
		case sampleAPI + "/git/blobs/" + oldBlob:
			fixtureBlob(t, w, oldBlob, "old")
		case forkAPI + "/git/blobs/" + newBlob:
			fixtureBlob(t, w, newBlob, "new")
		case sampleAPI + "/git/blobs/" + deletedBlob:
			fixtureBlob(t, w, deletedBlob, "gone")
		default:
			t.Errorf("unexpected GitHub request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}, "")
	provider := trace.NewTracerProvider(trace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	client.tracer = provider.Tracer("fixture")
	revision, err := client.Load(t.Context(), sampleURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(revision.Files) != 3 || revision.URL != sampleURL || revision.MergeBase != mergeBase || revision.Private || revision.RepositoryID != 200 {
		t.Fatalf("unexpected revision: %+v", revision)
	}
	renamed, deleted, symlink := revision.Files[0], revision.Files[1], revision.Files[2]
	if renamed.PreviousPath != "old.go" || renamed.Before == nil || *renamed.Before != "old" || renamed.After == nil || *renamed.After != "new" {
		t.Fatalf("incorrect rename: %+v", renamed)
	}
	if deleted.Before == nil || *deleted.Before != "gone" || deleted.After != nil {
		t.Fatalf("incorrect deletion: %+v", deleted)
	}
	if symlink.Limitation == "" || symlink.Before != nil || symlink.After != nil || len(symlink.Identity) != 64 {
		t.Fatalf("incorrect unsupported file: %+v", symlink)
	}
	if len(recorder.Ended()) == 0 {
		t.Fatal("source request spans missing")
	}
	for _, span := range recorder.Ended() {
		for _, field := range span.Attributes() {
			if field.Key != "reviewhatch.github.operation" && field.Key != "http.response.status_code" {
				t.Errorf("unexpected source span field %s", field.Key)
			}
		}
	}
}

func fixtureBlob(t *testing.T, w http.ResponseWriter, sha, content string) {
	t.Helper()
	respondJSON(t, w, map[string]string{
		"sha": sha, "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(content)),
	})
}

func TestLoadRejectsPrivateBeforeReadingSource(t *testing.T) {
	meta := fixtureMetadata(1, true)
	client := sourceClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != samplePull || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Errorf("requested files for an unauthorized repository: %s", r.URL.Path)
		}
		respondJSON(t, w, meta)
	}, "fixture")
	if _, err := client.Load(t.Context(), sampleURL, func(Ref) bool { return false }); !errors.Is(err, ErrPrivate) {
		t.Fatalf("expected private authorization error, got %v", err)
	}
}

func TestLoadRequiresSeparateAuthorizationForNonpublicFork(t *testing.T) {
	for _, visibility := range []string{"private", "internal"} {
		t.Run(visibility, func(t *testing.T) {
			meta := fixtureMetadata(0, true)
			meta.Head.Repo.Private = false
			meta.Head.Repo.Visibility = visibility
			reject := sourceClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != samplePull {
					t.Errorf("read source for an unapproved fork: %s", r.URL.Path)
				}
				respondJSON(t, w, meta)
			}, "fixture")
			if _, err := reject.Load(t.Context(), sampleURL, func(ref Ref) bool {
				return ref.Owner == "owner" && ref.Repo == "project"
			}); !errors.Is(err, ErrPrivate) {
				t.Fatalf("expected private authorization error, got %v", err)
			}
			allowed := sourceClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case samplePull:
					respondJSON(t, w, meta)
				case sampleAPI + "/compare/" + meta.Base.SHA + "..." + meta.Head.SHA:
					respondJSON(t, w, map[string]any{"merge_base_commit": map[string]string{"sha": meta.Base.SHA}})
				case samplePull + "/files":
					respondJSON(t, w, []manifestFile{})
				default:
					t.Errorf("unexpected GitHub request: %s", r.URL.Path)
				}
			}, "fixture")
			revision, err := allowed.Load(t.Context(), sampleURL, func(ref Ref) bool {
				return ref.Owner == "owner" && ref.Repo == "project" || ref == meta.Head.Repo.ref()
			})
			if head := revision.PrivateHead(); err != nil || head == nil || *head != meta.Head.Repo.ref() {
				t.Fatalf("expected a separately authorized fork scope, got %+v, %v", head, err)
			}
		})
	}
}

func TestLoadRejectsMovedRevisionAndIncompleteManifest(t *testing.T) {
	for _, missingFiles := range []bool{false, true} {
		t.Run(strconvBool(missingFiles), func(t *testing.T) {
			meta := fixtureMetadata(0, false)
			if missingFiles {
				meta.ChangedFiles = 1
			}
			loads := 0
			client := sourceClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case samplePull:
					loads++
					response := meta
					if loads > 1 {
						response.Head.SHA = repeatedSHA("3")
					}
					respondJSON(t, w, response)
				case sampleAPI + "/compare/" + meta.Base.SHA + "..." + meta.Head.SHA:
					respondJSON(t, w, map[string]any{"merge_base_commit": map[string]string{"sha": meta.Base.SHA}})
				case samplePull + "/files":
					respondJSON(t, w, []manifestFile{})
				default:
					t.Errorf("unexpected GitHub request: %s", r.URL.Path)
				}
			}, "")
			result, err := client.Load(t.Context(), sampleURL, nil)
			want := ErrChanged
			if missingFiles {
				want = errIncomplete
			}
			if !errors.Is(err, want) || len(result.Files) > 0 {
				t.Fatalf("expected no import and %v, got %+v, %v", want, result, err)
			}
		})
	}
}

func strconvBool(value bool) string {
	if value {
		return "incomplete"
	}
	return "moved"
}

func TestDiscussionPreservesThreadAndReplyAuthors(t *testing.T) {
	meta := fixtureMetadata(2, false)
	ref, err := Parse(sampleURL)
	if err != nil {
		t.Fatal(err)
	}
	revision := Revision{Ref: ref, RepositoryID: meta.Base.Repo.ID, Base: meta.Base.SHA, Head: meta.Head.SHA, headRepo: meta.headRepository()}
	client := sourceClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case samplePull:
			respondJSON(t, w, meta)
		case sampleAPI + "/issues/41/comments":
			respondJSON(t, w, []map[string]any{{
				"id": 1, "body": "Overall", "html_url": sampleURL + "#issuecomment-1", "user": map[string]string{"login": "reviewer"},
			}})
		case samplePull + "/reviews":
			respondJSON(t, w, []map[string]any{
				{"id": 2, "body": "Published", "html_url": sampleURL + "#pullrequestreview-2", "state": "COMMENTED", "submitted_at": "2026-01-10T00:00:00Z"},
				{"id": 3, "body": "Pending", "state": "PENDING"},
			})
		case "/graphql":
			var input graphqlInput
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			if r.Method != http.MethodPost || strings.Contains(input.Query, "mutation") {
				t.Error("GitHub GraphQL must use a read query")
			}
			switch {
			case input.Variables["thread"] == "inline-thread":
				respondJSON(t, w, fixtureReplies(meta, input.Variables["cursor"], sampleURL))
			case input.Variables["cursor"] == "page-two":
				respondJSON(t, w, fixtureThreads(meta, true))
			default:
				respondJSON(t, w, fixtureThreads(meta, false))
			}
		default:
			t.Errorf("unexpected GitHub request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}, "fixture")
	notes, err := client.Discussion(t.Context(), revision, nil)
	if err != nil {
		t.Fatal(err)
	}
	var authors []string
	for _, note := range notes {
		authors = append(authors, note.Author)
	}
	if !slices.Equal(authors, []string{"reviewer", "", "person", "bot[bot]", "previous"}) {
		t.Fatalf("unexpected returned notes/authors: %+v", notes)
	}
	if notes[2].Side != "old" || notes[2].Line != 3 || notes[2].EndLine != 5 ||
		notes[3].ThreadID != notes[2].ThreadID || !notes[4].Outdated || notes[4].Line != 7 {
		t.Fatalf("unexpected comments anchors: %+v", notes[2:])
	}
}

func TestDiscussionRejectsVisibilityChangeWhileLoading(t *testing.T) {
	meta := fixtureMetadata(0, false)
	ref, err := Parse(sampleURL)
	if err != nil {
		t.Fatal(err)
	}
	revision := Revision{Ref: ref, RepositoryID: meta.Base.Repo.ID, Base: meta.Base.SHA, Head: meta.Head.SHA, headRepo: meta.headRepository()}
	loads := 0
	client := sourceClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case samplePull:
			loads++
			response := meta
			response.Base.Repo.Private = loads > 1
			respondJSON(t, w, response)
		case sampleAPI + "/issues/41/comments":
			respondJSON(t, w, []map[string]any{{"id": 1, "body": "Fixture", "html_url": sampleURL + "#issuecomment-1"}})
		case samplePull + "/reviews":
			respondJSON(t, w, []map[string]any{})
		case "/graphql":
			respondJSON(t, w, fixtureThreads(meta, true))
		default:
			t.Errorf("unexpected GitHub request: %s", r.URL.Path)
		}
	}, "fixture")
	if notes, err := client.Discussion(t.Context(), revision, func(Ref) bool { return true }); !errors.Is(err, ErrChanged) || len(notes) != 0 {
		t.Fatalf("visibility change should discard discussion: %+v, %v", notes, err)
	}
}

func fixtureComment(id, author string) reviewComment {
	note := reviewComment{ID: id, Body: "Fixture comment", URL: sampleURL + "#discussion-" + id}
	note.Author.Login = author
	return note
}

func fixtureThreads(meta pullMetadata, secondPage bool) map[string]any {
	threads := []thread{
		{ID: "inline-thread", Path: "old.go", Side: "LEFT", StartSide: "LEFT", StartLine: 3, Line: 5, Comments: commentPage{
			Page: pageInfo{HasNext: true, EndCursor: "reply-two"}, Nodes: []reviewComment{fixtureComment("first", "person")},
		}},
		{ID: "resolved-thread", Resolved: true, Path: "new.go", Comments: commentPage{Nodes: []reviewComment{fixtureComment("hidden", "resolved")}}},
	}
	page := pageInfo{HasNext: true, EndCursor: "page-two"}
	if secondPage {
		page = pageInfo{}
		threads = []thread{{
			ID: "old-thread", Path: "old.go", Side: "LEFT", OriginalLine: 7, Outdated: true,
			Comments: commentPage{Nodes: []reviewComment{fixtureComment("old", "previous")}},
		}}
	}
	return map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
		"baseRefOid": meta.Base.SHA, "headRefOid": meta.Head.SHA,
		"reviewThreads": map[string]any{"pageInfo": page, "nodes": threads},
	}}}}
}

func fixtureReplies(meta pullMetadata, cursor any, origin string) map[string]any {
	var notes []reviewComment
	if cursor == "reply-two" && origin == sampleURL {
		notes = []reviewComment{fixtureComment("second", "bot[bot]")}
	}
	return map[string]any{"data": map[string]any{"node": map[string]any{
		"id": "inline-thread", "isResolved": false,
		"pullRequest": map[string]string{"baseRefOid": meta.Base.SHA, "headRefOid": meta.Head.SHA},
		"comments":    commentPage{Nodes: notes},
	}}}
}

func TestArchiveRedirectDoesNotForwardCredentials(t *testing.T) {
	api := httptest.NewRequest(http.MethodGet, "https://api.github.com/repos/owner/project/tarball/test", nil)
	redirect := httptest.NewRequest(http.MethodGet, "https://codeload.github.com/owner/project/tar.gz/test", nil)
	redirect.Header.Set("Authorization", "Bearer fixture")
	if err := archiveRedirect(redirect, []*http.Request{api}); err != nil || redirect.Header.Get("Authorization") != "" {
		t.Fatalf("archive redirect failed credential stripping: %v", err)
	}
	untrusted := httptest.NewRequest(http.MethodGet, "https://codeload.github.com.attacker.test/owner/project/tar.gz/test", nil)
	if err := archiveRedirect(untrusted, []*http.Request{api}); err == nil {
		t.Fatal("untrusted redirect allowed")
	}
}

func TestArchiveUsesCredentialsOnlyForPinnedPrivateSource(t *testing.T) {
	for _, tc := range []struct {
		name, side, want string
		base, head       bool
	}{
		{name: "public head", side: "new", base: true},
		{name: "private base", side: "old", base: true, want: "Bearer fixture"},
		{name: "private head", side: "new", head: true, want: "Bearer fixture"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref, err := Parse(sampleURL)
			if err != nil {
				t.Fatal(err)
			}
			meta := fixtureMetadata(0, tc.base)
			meta.Head.Repo.Private = tc.head
			revision := Revision{
				Ref: ref, RepositoryID: meta.Base.Repo.ID, MergeBase: meta.Base.SHA,
				Head: meta.Head.SHA, Private: tc.base, headRepo: meta.Head.Repo,
			}
			client := sourceClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != tc.want {
					t.Error("archive did not use the pinned source authorization")
				}
				w.WriteHeader(http.StatusOK)
			}, "fixture")
			body, err := client.Archive(t.Context(), revision, tc.side)
			if err != nil {
				t.Fatal(err)
			}
			if err := body.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

package prsource

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoadFilesFetchesConcurrentlyInManifestOrder(t *testing.T) {
	const count = 24
	baseTree, headTree := repeatedSHA("c"), repeatedSHA("d")
	var inFlight, peak, treeReads atomic.Int32
	blobSHA := func(index int) string { return fmt.Sprintf("%040x", index+1) }
	client := sourceClient(t, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, sampleAPI+"/git/")
		switch {
		case path == "commits/"+repeatedSHA("a"):
			respondJSON(t, w, map[string]any{"sha": repeatedSHA("a"), "tree": map[string]string{"sha": baseTree}})
		case path == "commits/"+repeatedSHA("b"):
			respondJSON(t, w, map[string]any{"sha": repeatedSHA("b"), "tree": map[string]string{"sha": headTree}})
		case path == "trees/"+headTree:
			treeReads.Add(1)
			entries := make([]treeEntry, count)
			for index := range entries {
				entries[index] = treeEntry{Path: fmt.Sprintf("f%02d.txt", index), Mode: "100644", Type: "blob",
					SHA: blobSHA(index), Size: int64(len(fmt.Sprintf("file %d\n", index)))}
			}
			respondJSON(t, w, map[string]any{"sha": headTree, "tree": entries})
		case strings.HasPrefix(path, "blobs/"):
			current := inFlight.Add(1)
			defer inFlight.Add(-1)
			for previous := peak.Load(); current > previous && !peak.CompareAndSwap(previous, current); previous = peak.Load() {
			}
			time.Sleep(20 * time.Millisecond)
			var index int
			_, _ = fmt.Sscanf(strings.TrimPrefix(path, "blobs/"), "%x", &index)
			content := fmt.Sprintf("file %d\n", index-1)
			respondJSON(t, w, map[string]string{"sha": blobSHA(index - 1), "encoding": "base64",
				"content": base64.StdEncoding.EncodeToString([]byte(content))})
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}, "")
	project := fixtureRepository(200, "owner", "project", false)
	revision := Revision{Ref: project.ref(), MergeBase: repeatedSHA("a"), Head: repeatedSHA("b"), headRepo: project}
	manifest := make([]manifestFile, count)
	for index := range manifest {
		manifest[index] = manifestFile{Path: fmt.Sprintf("f%02d.txt", index), Status: "added", SHA: blobSHA(index)}
	}
	files, err := client.loadFiles(t.Context(), "", revision, manifest)
	if err != nil || len(files) != count {
		t.Fatalf("loaded %d files, %v", len(files), err)
	}
	for index, file := range files {
		if file.Path != manifest[index].Path || file.After == nil || *file.After != fmt.Sprintf("file %d\n", index) {
			t.Fatalf("file %d = %+v", index, file)
		}
	}
	if peak.Load() < 2 || peak.Load() > fileConcurrency || treeReads.Load() != 1 {
		t.Fatalf("peak concurrency %d, tree reads %d", peak.Load(), treeReads.Load())
	}
}

func TestLoadReportsGitHubRateLimit(t *testing.T) {
	client := sourceClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
	}, "")
	if _, err := client.Load(t.Context(), sampleURL, func(Ref) bool { return true }); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected a rate limit error, got %v", err)
	}
}

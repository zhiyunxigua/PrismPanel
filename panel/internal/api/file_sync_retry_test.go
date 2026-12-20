package api

import (
	"context"
	"strconv"
	"testing"
	"time"
)

func TestRetryMissingSourceIsFailure(t *testing.T) {
	target := fileSyncTarget{NodeID: "b", InstanceID: "game"}
	old := newFileSyncItem(target, syncSourceFile{Path: "plugins/old.jar", Type: "file"})
	task := &fileSyncTask{
		snap:    fileSyncSnapshot{Total: 1, Items: []fileSyncItem{old}},
		request: fileSyncRequest{Targets: []fileSyncTarget{target}, Paths: []fileSyncPath{{Path: "plugins/new.jar", Type: "file"}}},
	}
	(&Server{}).runFileSync(task, context.Background(), map[string]struct{}{old.ID: {}})
	s := task.snapshot()
	if s.Status != "completed_with_errors" || s.Failed != 1 || s.Completed != 0 || s.Items[0].Status != "failed" || s.Items[0].Stage != "listing" {
		t.Fatalf("incorrect status: %+v", s)
	}
}

func TestFileSyncRetention(t *testing.T) {
	now := time.Now().UTC()
	s := &Server{fileSync: map[string]*fileSyncTask{
		"active": {snap: fileSyncSnapshot{Status: "running", CreatedAt: now.Add(-48 * time.Hour)}},
		"old":    {snap: fileSyncSnapshot{Status: "failed", FinishedAt: timePtr(now.Add(-25 * time.Hour))}},
	}}
	for i := 0; i < 101; i++ {
		s.fileSync[strconv.Itoa(i)] = &fileSyncTask{snap: fileSyncSnapshot{Status: "completed", FinishedAt: timePtr(now.Add(-time.Duration(i) * time.Minute))}}
	}
	s.pruneFileSyncs(now)
	if len(s.fileSync) != 101 || s.fileSync["active"] == nil || s.fileSync["old"] != nil || s.fileSync["100"] != nil || s.fileSync["0"] == nil {
		t.Fatal("incorrect retained tasks")
	}
}

package backupapi

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

func TestSetRunnerLogsPhaseAndCauseOfFailure(t *testing.T) {
	fx := newBackupFixture(t)
	buf := captureLog(t)
	runner := fixtureRunner(t, fx, "unused")
	runner.Snapshot = func(context.Context, string, string) error { return os.ErrPermission }
	_, failure := runner.Run(context.Background(), Job{JobID: "j_test"})
	if failure == nil || failure.Code != "snapshot_failed" || strings.Contains(failure.Message, "permission") {
		t.Fatalf("API failure changed: %+v", failure)
	}
	out := buf.String()
	for _, want := range []string{"backup stage failed", "job_id=j_test", "phase=snapshot", "permission denied"} {
		if !strings.Contains(out, want) {
			t.Errorf("log missing %q:\n%s", want, out)
		}
	}

	buf.Reset()
	fx = newBackupFixture(t)
	if err := os.Remove(filepath.Join(fx.uploads, "user-a/meal/meal.jpg")); err != nil {
		t.Fatal(err)
	}
	_, _ = fixtureRunner(t, fx, "unused").Run(context.Background(), Job{JobID: "j_missing"})
	out = buf.String()
	if !strings.Contains(out, "phase=missing_upload") || !strings.Contains(out, "meal.jpg") {
		t.Errorf("missing-upload cause not logged:\n%s", out)
	}
}

func TestServiceLogsPanicFramesWithoutPanicValue(t *testing.T) {
	buf := captureLog(t)
	service := newTestService(t, RunnerFunc(func(context.Context, Job) (*Evidence, *Error) {
		panic("SECRET diary text")
	}))
	_, failure := service.executeRunner(Job{JobID: "j_panic"})
	if failure == nil || failure.Code != "internal" {
		t.Fatalf("failure = %+v", failure)
	}
	out := buf.String()
	if !strings.Contains(out, "backup job panicked") || !strings.Contains(out, "panic_frames=") || strings.Contains(out, "SECRET") {
		t.Errorf("unexpected panic log:\n%s", out)
	}
}

func manifestOfSize(t *testing.T, target int) BackupManifest {
	t.Helper()
	m := BackupManifest{FormatVersion: 1}
	// Grow one upload path until the encoded manifest has exactly target bytes.
	m.Uploads = []BackupManifestFile{{Path: ""}}
	enc, err := marshalManifestNoLimit(m)
	if err != nil {
		t.Fatal(err)
	}
	m.Uploads[0].Path = strings.Repeat("a", target-len(enc))
	return m
}

func marshalManifestNoLimit(m BackupManifest) ([]byte, error) {
	var b bytes.Buffer
	err := json.NewEncoder(&b).Encode(m)
	return bytes.TrimRight(b.Bytes(), "\n"), err
}

func TestManifestLimitBoundaryIsSharedByCaptureAndRestore(t *testing.T) {
	buf := captureLog(t)
	atLimit := manifestOfSize(t, maxManifestBytes)
	if enc, err := marshalManifest(atLimit); err != nil || len(enc) != maxManifestBytes {
		t.Fatalf("manifest of exactly the limit refused: len=%d err=%v", len(enc), err)
	}
	over := manifestOfSize(t, maxManifestBytes+1)
	if _, err := marshalManifest(over); err == nil || !strings.Contains(err.Error(), "limit is 16777216") {
		t.Fatalf("manifest over the limit accepted or unclear error: %v", err)
	}
	if maxManifestBytes != 16<<20 || manifestWarnBytes != 12<<20 {
		t.Fatalf("limits changed: %d %d", maxManifestBytes, manifestWarnBytes)
	}
	warnLargeManifest(manifestWarnBytes-1, 1)
	if buf.Len() != 0 {
		t.Fatalf("warned below 12 MiB: %s", buf)
	}
	warnLargeManifest(manifestWarnBytes, 7)
	if !strings.Contains(buf.String(), "level=WARN") || !strings.Contains(buf.String(), "files=7") {
		t.Fatalf("no warning at 12 MiB: %s", buf)
	}
}

func TestRestoreAcceptsManifestHeaderUpToSharedLimit(t *testing.T) {
	for _, tc := range []struct {
		size int64
		ok   bool
	}{{maxManifestBytes, true}, {maxManifestBytes + 1, false}} {
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		if err := w.WriteHeader(&tar.Header{Name: ArchiveManifestName, Typeflag: tar.TypeReg, Size: tc.size, Mode: 0o600, Format: tar.FormatUSTAR}); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "backup.tar")
		if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := verifyRestoredArchive(context.Background(), path, t.TempDir(), "")
		// A header within the limit passes the size check and fails later on the short body.
		gotSizeRefusal := err != nil && err.Error() == "backup manifest missing or invalid"
		if tc.ok && gotSizeRefusal {
			t.Errorf("size %d refused by restore", tc.size)
		}
		if !tc.ok && !gotSizeRefusal {
			t.Errorf("size %d not refused by restore: %v", tc.size, err)
		}
	}
}

package buildinfo

import (
	gobuildinfo "debug/buildinfo"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func TestMissingMetadataDoesNotInventProvenance(t *testing.T) {
	for _, metadata := range []*debug.BuildInfo{nil, {}} {
		if info := fromBuildInfo(metadata); info != (Info{}) {
			t.Fatalf("missing metadata produced provenance: %+v", info)
		}
	}
}

func TestEmbeddedProvenanceSurvivesParsingAndRendering(t *testing.T) {
	const revision = "0123456789abcdef0123456789abcdef01234567"
	const commitTime = "2026-09-22T12:34:56Z"
	const moduleVersion = "v0.14.1-0.20260922123456-0123456789ab"
	metadata := &debug.BuildInfo{
		GoVersion: "go1.26.5",
		Main:      debug.Module{Path: "poste", Version: moduleVersion},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: revision},
			{Key: "vcs.time", Value: commitTime},
			{Key: "vcs.modified", Value: "true"},
		},
	}
	info := fromBuildInfo(metadata)
	if info.Version != moduleVersion {
		t.Fatalf("offline module version was replaced: %q", info.Version)
	}
	if !info.Dirty {
		t.Fatal("modified checkout was reported without dirty state")
	}
	rendered := info.String()
	for _, value := range []string{revision, commitTime, metadata.GoVersion, moduleVersion, "dirty"} {
		if !strings.Contains(rendered, value) {
			t.Errorf("build identity %q lost %q", rendered, value)
		}
	}
}

func TestDirtyRequiresExplicitModifiedMetadata(t *testing.T) {
	for _, value := range []string{"", "false", "invalid"} {
		metadata := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.modified", Value: value}}}
		if info := fromBuildInfo(metadata); info.Dirty {
			t.Errorf("vcs.modified=%q was reported dirty", value)
		}
	}
}

func TestCurrentUsesReleaseVersionAndRuntimeMetadata(t *testing.T) {
	info := Current()
	if info.Version != Version {
		t.Fatalf("running release version = %q; want %q", info.Version, Version)
	}
	if metadata, ok := debug.ReadBuildInfo(); ok && info.GoVersion != runtime.Version() {
		t.Fatalf("running Go version = %q; want %q (embedded %+v)", info.GoVersion, runtime.Version(), metadata)
	}
}

func TestReadBinaryRejectsUnrelatedGoExecutable(t *testing.T) {
	name := "go"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(runtime.GOROOT(), "bin", name)
	metadata, err := gobuildinfo.ReadFile(path)
	if err != nil {
		t.Fatalf("read Go tool fixture: %v", err)
	}
	if metadata.Main.Path == "poste" {
		t.Fatal("Go tool fixture unexpectedly belongs to poste")
	}
	info, err := ReadBinary(path)
	if err == nil {
		t.Fatalf("accepted unrelated main module %q: %+v", metadata.Main.Path, info)
	}
}

func TestReadBinaryPreservesFileErrors(t *testing.T) {
	_, err := ReadBinary(filepath.Join(t.TempDir(), "missing-poste"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing binary error = %v; want os.ErrNotExist", err)
	}
}

func TestReadBinaryRejectsFileWithoutBuildMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "poste")
	if err := os.WriteFile(path, []byte("not a Go executable"), 0600); err != nil {
		t.Fatal(err)
	}
	if info, err := ReadBinary(path); err == nil {
		t.Fatalf("accepted file without embedded build metadata: %+v", info)
	}
}

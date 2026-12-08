package update

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallReplacesExecutableWithoutChangingOpenInode(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "poste")
	candidate := filepath.Join(dir, "new")
	if err := os.WriteFile(target, []byte("old executable"), 0755); err != nil {
		t.Fatal(err)
	}
	running, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer running.Close()
	if err = os.WriteFile(candidate, []byte("new executable"), 0755); err != nil {
		t.Fatal(err)
	}
	restarted := false
	err = install(candidate, target, func() error {
		data, e := os.ReadFile(target)
		if e != nil {
			return e
		}
		if string(data) != "new executable" {
			return errors.New("restart used old binary")
		}
		restarted = true
		return nil
	}, func() error {
		if !restarted {
			return errors.New("recorded before restart verified")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	old, err := io.ReadAll(running)
	if err != nil || string(old) != "old executable" {
		t.Fatalf("running inode was overwritten: %q %v", old, err)
	}
	installed, err := os.ReadFile(target)
	if err != nil || string(installed) != "new executable" {
		t.Fatalf("installed=%q %v", installed, err)
	}
}

func TestInstallRollsBackDaemonAndRecordFailures(t *testing.T) {
	for _, failure := range []string{"restart", "record"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "poste")
			candidate := filepath.Join(dir, "new")
			os.WriteFile(target, []byte("old"), 0755)
			os.WriteFile(candidate, []byte("new"), 0755)
			restarts := 0
			err := install(candidate, target, func() error {
				restarts++
				if failure == "restart" && restarts == 1 {
					return errors.New("daemon failed")
				}
				if restarts == 2 {
					data, _ := os.ReadFile(target)
					if string(data) != "old" {
						t.Fatal("rollback daemon restarted before binary restored")
					}
				}
				return nil
			}, func() error {
				if failure == "record" {
					return errors.New("disk full")
				}
				return nil
			})
			if err == nil {
				t.Fatal("failed update reported success")
			}
			data, _ := os.ReadFile(target)
			if string(data) != "old" || restarts != 2 {
				t.Fatalf("rollback=%q restarts=%d", data, restarts)
			}
		})
	}
}

func TestFailedFirstInstallLeavesNoExecutable(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "poste")
	candidate := filepath.Join(dir, "new")
	os.WriteFile(candidate, []byte("new"), 0755)
	err := install(candidate, target, func() error { return nil }, func() error { return errors.New("receipt write failed") })
	if err == nil {
		t.Fatal("failed installation reported success")
	}
	if _, err = os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("failed first install left executable: %v", err)
	}
}

func TestCheckoutDiscoveryUsesRecordedWorktree(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module poste\n"), 0600)
	os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: /elsewhere"), 0600)
	if err := saveReceipt(Receipt{Source: root}); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	t.Chdir(outside)
	got, err := sourceDirectory("")
	if err != nil || got != root {
		t.Fatalf("recorded worktree=%q %v", got, err)
	}
	if _, err = sourceDirectory(outside); err == nil {
		t.Fatal("explicit unrelated source silently fell back to stored checkout")
	}
	// Even if CWD itself looks like a Poste checkout, recordedSource() takes priority
	// over CWD so an untrusted directory cannot hijack `poste --update`.
	untrusted := t.TempDir()
	os.WriteFile(filepath.Join(untrusted, "go.mod"), []byte("module poste\n"), 0600)
	os.WriteFile(filepath.Join(untrusted, ".git"), []byte("gitdir: /evil"), 0600)
	t.Chdir(untrusted)
	got, err = sourceDirectory("")
	if err != nil || got != root {
		t.Fatalf("untrusted CWD hijacked recorded checkout: got=%q want=%q err=%v", got, root, err)
	}
}

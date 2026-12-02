package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDistroSyslogParent(t *testing.T) {
	for _, tc := range []struct {
		name, secured, parent string
		mode                  os.FileMode
		want                  bool
	}{
		{"ubuntu syslog dir", officialLogRoot, "/var/log", 0775, true},
		{"child of official log", officialLogRoot + "/sing-box.log", "/var/log", 0775, true},
		{"group writable without other", officialLogRoot, "/var/log", 0770, true},
		{"setgid syslog dir", officialLogRoot, "/var/log", os.ModeSetgid | 0775, true},
		{"other writable", officialLogRoot, "/var/log", 0777, false},
		{"sticky world writable", officialLogRoot, "/var/log", os.ModeSticky | 0777, false},
		{"not group writable", officialLogRoot, "/var/log", 0755, false},
		{"sibling of official log", "/var/log/ctlvps-other", "/var/log", 0775, false},
		{"prefix lookalike", "/var/log/ctlvps-evil/x", "/var/log", 0775, false},
		{"the syslog dir itself", "/var/log", "/var/log", 0775, false},
		{"different parent", officialLogRoot, "/var", 0775, false},
		{"tmp", "/tmp/ctlvps", "/tmp", 0777, false},
		{"nested group writable", officialLogRoot + "/nested", officialLogRoot, 0775, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := distroSyslogParent(tc.secured, tc.parent, tc.mode); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestSecureDirRejectsWritableAncestorsOutsideSyslogDir(t *testing.T) {
	// /tmp is other-writable on a normal host. A path there must not become a
	// proxy directory, and the syslog exception must not apply to it.
	err := secureDir(filepath.Join(t.TempDir(), "leaf"), 0, 0, 0755)
	if err == nil || (!strings.Contains(err.Error(), "writable proxy parent") && !strings.Contains(err.Error(), "untrusted proxy parent")) {
		t.Fatalf("unsafe parent accepted: %v", err)
	}
}

// Exercises the real ancestor walk when this host's /var/log is already the
// group-writable distro directory. It does not chmod /var/log.
func TestSecureDirOfficialLogKeepsSyslogParent(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root required to create the official log directory")
	}
	parent, err := os.Lstat("/var/log")
	if err != nil {
		t.Fatal(err)
	}
	if parent.Mode()&os.ModeSymlink != 0 || !distroSyslogParent(officialLogRoot, "/var/log", parent.Mode()) {
		t.Skip("/var/log is not the group-writable distro syslog directory")
	}
	before := parent.Mode().Perm()
	_, rootErr := os.Lstat(officialLogRoot)
	createdRoot := os.IsNotExist(rootErr)
	leaf := filepath.Join(officialLogRoot, "securedir-test")
	t.Cleanup(func() {
		_ = os.RemoveAll(leaf)
		if createdRoot {
			_ = os.Remove(officialLogRoot)
		}
	})
	if err = secureDir(leaf, 0, 0, 0755); err != nil {
		t.Fatal(err)
	}
	after, err := os.Lstat("/var/log")
	if err != nil || after.Mode().Perm() != before {
		t.Fatalf("/var/log mode changed from %o: %v %v", before, after, err)
	}
	st, err := os.Lstat(leaf)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0755 {
		t.Fatalf("leaf: %v %v", st, err)
	}
	if err = secureDir("/var/log/not-ctlvps-test", 0, 0, 0755); err == nil || !strings.Contains(err.Error(), "writable proxy parent /var/log") {
		t.Fatalf("non-official directory under /var/log accepted: %v", err)
	}
}

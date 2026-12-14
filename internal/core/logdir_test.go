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
		{"setgid syslog dir", officialLogRoot, "/var/log", os.ModeSetgid | 0775, false},
		{"setuid syslog dir", officialLogRoot, "/var/log", os.ModeSetuid | 0775, false},
		{"sticky syslog dir", officialLogRoot, "/var/log", os.ModeSticky | 0775, false},
		{"other writable", officialLogRoot, "/var/log", 0777, false},
		{"sticky world writable", officialLogRoot, "/var/log", os.ModeSticky | 0777, false},
		{"not group writable", officialLogRoot, "/var/log", 0755, false},
		{"sibling of official log", "/var/log/ctlvps-other", "/var/log", 0775, false},
		{"prefix lookalike", "/var/log/ctlvps-evil/x", "/var/log", 0775, false},
		{"escaped log root", officialLogRoot + "/../other", "/var/log", 0775, false},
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
	// The system temp directory may itself be reached through a symlink.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(dir, 0775); err != nil {
		t.Fatal(err)
	}
	err = secureDir(filepath.Join(dir, "leaf"), 0, 0, 0755)
	if err == nil || (!strings.Contains(err.Error(), "writable proxy parent") && !strings.Contains(err.Error(), "untrusted proxy parent")) {
		t.Fatalf("unsafe parent accepted: %v", err)
	}
}

// Exercise the same ownership and file type checks as the ancestor walk
// without creating or removing anything under the host's /var/log.
func TestOfficialLogParentTrust(t *testing.T) {
	if got := DefaultPaths(t.TempDir()).LogDir; got != "/var/log/ctlvps" {
		t.Fatalf("unexpected default log directory %q", got)
	}
	for _, tc := range []struct {
		name  string
		owner uint32
		mode  os.FileMode
		want  bool
	}{
		{"root owned", 0, os.ModeDir | 0775, true},
		{"read only to group", 0, os.ModeDir | 0755, true},
		{"other owner", 1000, os.ModeDir | 0775, false},
		{"symlink", 0, os.ModeSymlink | 0775, false},
		{"regular file", 0, 0775, false},
		{"world writable", 0, os.ModeDir | 0777, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkProxyDir(officialLogRoot, "/var/log", tc.owner, tc.mode)
			if (err == nil) != tc.want {
				t.Fatalf("parent validation returned %v, want accepted=%t", err, tc.want)
			}
		})
	}
}

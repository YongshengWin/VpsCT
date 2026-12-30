#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=install.sh
source ./install.sh
reject() {
  if "$@"; then printf "Invalid argument accepted by %s\n" "$1" >&2; return 1; fi
}
valid_repo 'example/ctlvps'
reject valid_repo 'example/../../elsewhere'
valid_version v1.2.3
valid_version v1.2.3-rc.1
[[ "$(version_order v1.2.3-rc.1)" == '1.2.3~rc.1' ]]
reject valid_version '../../tmp'
valid_domain panel.example.com
valid_domain a-b.example.com
reject valid_domain 'panel.example.com;id'
reject valid_domain 'a..example.com'
reject valid_domain 'https://example.com'
reject valid_domain 'example.com.'
reject valid_domain '127.0.0.1'
reject valid_domain '-bad.example.com'
valid_site_url https://panel.example.com:8443
reject valid_site_url https://panel.example.com:65536
reject valid_site_url https://panel.example.com:0
reject valid_site_url http://panel.example.com
reject valid_site_url 'https://user:password@example.com'
reject valid_site_url $'https://example.com\nEVIL=1'
bash install.sh --help >/dev/null
if bash install.sh --repo >/dev/null 2>&1; then
  printf 'missing argument accepted\n' >&2; exit 1
fi
# A corrupt/unreadable recovery archive must never delete the failed data.
(
  restore_fixture=$(mktemp -d)
  trap 'rm -rf -- "$restore_fixture"' EXIT
  INSTALL_DIR="$restore_fixture/install"
  PREVIOUS="$INSTALL_DIR/releases/old"
  WORK="$restore_fixture/work"
  BACKUP="$INSTALL_DIR/backups/test"
  mkdir -p "$PREVIOUS" "$WORK" "$BACKUP" "$INSTALL_DIR/data"
  touch "$PREVIOUS/VERIFIED-SHA256"
  printf '#!/bin/sh\nexit 0\n' > "$PREVIOUS/ctlvpsd"
  chmod 0755 "$PREVIOUS/ctlvpsd"
  cat > "$WORK/backup-tool" <<'FIXTURE'
#!/bin/sh
[ "$1" = check-recovery ]
FIXTURE
  chmod 0755 "$WORK/backup-tool"
  printf 'keep failed data\n' > "$INSTALL_DIR/data/marker"
  if restore_previous; then printf 'invalid recovery unexpectedly succeeded\n' >&2; exit 1; fi
  [[ -f "$INSTALL_DIR/data/marker" ]]
)
printf 'Installer argument checks passed\n'

# Local builds are recognised instead of being ordered against releases.
for local_build in dev abc1234 abc1234-dirty v0.1.10-3-gabc1234 v0.1.10-3-gabc1234-dirty v0.1.10-pre-12-g0123456789ab v0.1.10-dirty ''; do
  development_version "$local_build" || { printf 'local build %s treated as a release\n' "$local_build" >&2; exit 1; }
done
for release_tag in v0.1.10 v0.1.10-pre v0.1.10-rc.1 v0.1.999-ci v1.2.3-maintenance-test; do
  reject development_version "$release_tag"
done
[[ "$(printable_version 'v0.1.10-3-gabc1234-dirty')" == 'v0.1.10-3-gabc1234-dirty' ]]
[[ "$(printable_version $'dev\nEVIL=1')" == '无法识别' ]]

# Schema preflight: refuse before anything is stopped, naming both versions.
(
  fixture=$(mktemp -d)
  trap 'rm -rf -- "$fixture"' EXIT
  INSTALL_DIR="$fixture/install" ENV_FILE="$fixture/ctlvpsd.env" VERSION=v9.9.9
  package="$fixture/package"
  mkdir -p "$package" "$INSTALL_DIR/data"
  printf 'CTLVPS_DATA_DIR=%s\n' "$INSTALL_DIR/data" > "$ENV_FILE"
  # The stub is literal script text; nothing here should expand.
  # shellcheck disable=SC2016
  printf '#!/bin/sh\n[ "$1" = schema-version ] && [ $# = 1 ] && echo 40\n' > "$package/ctlvpsd"
  chmod 0755 "$package/ctlvpsd"
  installed_schema=40
  read_schema_version() { printf '%s\n' "$installed_schema"; }

  # Releases published before the field existed keep the previous behaviour.
  schema_preflight "$package" >/dev/null
  [[ "$SCHEMA_CHECKED" == 0 ]]

  printf '40\n' > "$package/SCHEMA_VERSION"
  # No database yet: nothing can be too new.
  schema_preflight "$package" >/dev/null
  [[ "$SCHEMA_CHECKED" == 1 ]]
  : > "$INSTALL_DIR/data/ctlvps.db"
  for installed_schema in 0 39 40; do
    schema_preflight "$package" >/dev/null
    [[ "$SCHEMA_CHECKED" == 1 ]]
  done

  installed_schema=43
  status=0
  message=$( (CTLVPS_PREFLIGHT_REPORT="$fixture/report"; schema_preflight "$package") 2>&1 ) || status=$?
  [[ "$status" == 21 ]] || { printf 'newer database exit status %s\n' "$status" >&2; exit 1; }
  [[ "$message" == *'为 40'* && "$message" == *'的 43'* && "$message" == *'尚未停止服务'* && "$message" == *'docs/operations.md'* ]] ||
    { printf 'refusal lacks both versions or the way out: %s\n' "$message" >&2; exit 1; }
  [[ "$(cat "$fixture/report")" == 'schema_too_new database=43 target=40' ]]

  # The field must describe the packaged program, and unreadable state stops early.
  printf '41\n' > "$package/SCHEMA_VERSION"
  if (schema_preflight "$package") >/dev/null 2>&1; then printf 'inconsistent schema field accepted\n' >&2; exit 1; fi
  printf '../x\n' > "$package/SCHEMA_VERSION"
  if (schema_preflight "$package") >/dev/null 2>&1; then printf 'invalid schema field accepted\n' >&2; exit 1; fi
  printf '40\n' > "$package/SCHEMA_VERSION"
  read_schema_version() { return 1; }
  if (schema_preflight "$package") >/dev/null 2>&1; then printf 'unreadable database accepted\n' >&2; exit 1; fi
)
printf 'Installer schema preflight checks passed\n'

# Withdrawn ARM hosts must fail before root/service checks or any mutation.
if (
  uname() { if [[ "$1" == -s ]]; then echo Linux; else echo aarch64; fi; }
  check_environment
) > /dev/null 2>&1; then
  printf 'ARM architecture unexpectedly accepted\n' >&2; exit 1
fi

#!/bin/sh
# Installs NOVA on this server. The whole script is one function that is
# called in the last line, so a broken download does nothing at all.
#
# It recognises the system, adds NOVA's signed package source with a key of
# its own, and asks the system's package manager to install. Nothing else.
#
#   sh install.sh [--yes] [--version X.Y.Z] [--low-memory] [--strict]
set -eu

# PLACEHOLDER: the project has no domain yet. The release fills in both values.
NOVA_REPOSITORY="${NOVA_REPOSITORY:-https://repository.invalid/nova}"
NOVA_KEY_SHA256="${NOVA_KEY_SHA256:-}"
NOVA_CHANNEL="${NOVA_CHANNEL:-stable}"
SCRIPT_VERSION=1

say() { printf '%s\n' "$*"; }
stop() { printf '\n%s\n' "$1" >&2; shift; for l in "$@"; do printf '%s\n' "$l" >&2; done; exit 1; }

plan() {
  cat <<'PLAN'
NOVA will be installed on this server:

# plan from packaging/manifest.json
  Added:      a package source with its own key, the package nova-desktop, folders /etc/nova, /var/lib/nova, /run/nova
  Accounts:   nova-web, nova-core, nova-engine, nova-sender, nova-data, nova-names, nova-ext (none can sign in)
  Ports:      8443 for the desktop, 8444 for previews of your applications; only on 127.0.0.1, not reachable from the network
  Untouched:  SSH, the firewall, running containers, websites, databases and scheduled tasks
  Removal:    sudo nova remove
# end of plan

PLAN
}

fetch() { # address file
  if command -v curl >/dev/null 2>&1; then
    curl --fail --silent --show-error --location --proto '=https,http' --max-time 120 --output "$2" "$1"
  else
    wget --quiet --timeout=120 --output-document="$2" "$1"
  fi || stop "This server cannot reach the download address." \
    "Blocked address: $1" "Check the network and the firewall of your provider, or use a mirror: NOVA_REPOSITORY=https://… sh install.sh"
}

# Removes what this script added, if the installation did not begin.
undo() {
  # shellcheck disable=SC2086 # a list of fixed paths
  [ "$handed" = 1 ] || rm -f $source_files
}

finish() {
  code=$?
  [ "$code" = 0 ] || undo
  rm -rf "$tmp"
  rmdir "$lock" 2>/dev/null || true
  exit "$code"
}

checked() { # program: the check is a role of the program that will be installed
  set --  "$1" check --time-source "$NOVA_REPOSITORY"
  [ "$strict" = 0 ] || set -- "$@" --strictness strict
  [ "$low" = 0 ] || set -- "$@" --low-memory
  say "" "Checking this server:"
  "$@" || stop "NOVA was not installed. Nothing was changed."
}

# Waits up to ten minutes if the system is installing something else, and says
# which program holds the lock.
apt() { apt-get -o DPkg::Lock::Timeout=600 "$@"; }

install_deb() {
  keyring=/usr/share/keyrings/nova-desktop.asc
  list=/etc/apt/sources.list.d/nova-desktop.sources
  source_files="$list $keyring"
  install -m 0644 "$tmp/key" "$keyring"
  # The key vouches only for this one source.
  cat > "$list" <<SOURCE
# Package source of NOVA. Removed by: sudo nova remove
Types: deb
URIs: $NOVA_REPOSITORY/deb
Suites: $NOVA_CHANNEL
Components: main
Signed-By: $keyring
SOURCE
  export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
  apt update -o Dir::Etc::sourcelist="$list" -o Dir::Etc::sourceparts=- -o APT::Get::List-Cleanup=0 -qq ||
    stop "The downloaded package could not be verified, so it was not installed." "The address was: $NOVA_REPOSITORY"
  package=nova-desktop
  [ -z "$version" ] || package="nova-desktop=$version-1"
  # apt checks the signature of the source and the checksum of the package.
  chmod 0711 "$tmp"
  install -d -o _apt -m 0755 "$tmp/apt" # apt downloads with an account without rights
  (cd "$tmp/apt" && apt download -qq "$package") ||
    stop "The downloaded package could not be verified, so it was not installed." "Wanted: $package from $NOVA_REPOSITORY"
  file=$(find "$tmp" -name 'nova-desktop_*.deb')
  chown -R 0:0 "$tmp/apt"
  dpkg-deb --fsys-tarfile "$file" | tar -x -C "$tmp" ./usr/bin/nova
  checked "$tmp/usr/bin/nova"
  NOVA_PACKAGE_SHA256=$(sha256sum "$file" | cut -d' ' -f1)
  export NOVA_PACKAGE_SHA256 NOVA_SOURCE_FILES="$source_files"
  handed=1
  say "" "Installing:"
  apt install -y -qq "$file"
}

install_rpm() {
  keyring=/etc/pki/rpm-gpg/RPM-GPG-KEY-nova-desktop
  list=/etc/yum.repos.d/nova-desktop.repo
  source_files="$list $keyring"
  mkdir -p /etc/pki/rpm-gpg
  install -m 0644 "$tmp/key" "$keyring"
  cat > "$list" <<SOURCE
# Package source of NOVA. Removed by: sudo nova remove
[nova-desktop]
name=NOVA
baseurl=$NOVA_REPOSITORY/rpm/$NOVA_CHANNEL/\$basearch
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file://$keyring
SOURCE
  package=nova-desktop
  [ -z "$version" ] || package="nova-desktop-$version"
  dnf -y -q install --downloadonly --downloaddir="$tmp" "$package" ||
    stop "The downloaded package could not be verified, so it was not installed." "Wanted: $package from $NOVA_REPOSITORY"
  file=$(find "$tmp" -name 'nova-desktop*.rpm')
  # The program is run for the check, so its signature is looked at before.
  mkdir "$tmp/keys"
  rpmkeys --dbpath "$tmp/keys" --import "$keyring"
  rpmkeys --dbpath "$tmp/keys" --checksig "$file" >/dev/null ||
    stop "The downloaded package could not be verified, so it was not installed."
  (cd "$tmp" && rpm2archive "$file" >/dev/null && tar -xzf "$file.tgz" ./usr/bin/nova)
  checked "$tmp/usr/bin/nova"
  NOVA_PACKAGE_SHA256=$(sha256sum "$file" | cut -d' ' -f1)
  export NOVA_PACKAGE_SHA256 NOVA_SOURCE_FILES="$source_files"
  handed=1
  say "" "Installing:"
  dnf -y -q install "$file"
}

main() {
  yes=0 version='' low=0 strict=0 handed=0 source_files=''
  while [ $# -gt 0 ]; do
    case "$1" in
      --yes) yes=1 ;;
      --low-memory) low=1 ;;
      --strict) strict=1 ;;
      --version)
        [ $# -gt 1 ] || stop "--version needs a number, such as 1.2.3."
        shift
        version=$1 ;;
      *) stop "Unknown word: $1" "Allowed: --yes, --version X.Y.Z, --low-memory, --strict" ;;
    esac
    shift
  done
  case "$version" in *[!0-9A-Za-z.~-]*) stop "This is not a version: $version" ;; esac
  case "$NOVA_CHANNEL" in stable | early | nightly) ;; *) stop "The channel is stable, early or nightly." ;; esac
  case "$NOVA_REPOSITORY" in
    *[!A-Za-z0-9:/._~-]*) stop "This is not a web address: $NOVA_REPOSITORY" ;;
    https://* | http://127.0.0.1:* | http://127.0.0.1/*) ;;
    *) stop "The address of the package source has to begin with https://." ;;
  esac
  [ "$(id -u)" = 0 ] || stop "This needs administrator rights on the server." \
    "NOVA adds a package source, accounts and services. Run the same command again with sudo in front of sh."
  if command -v apt-get >/dev/null 2>&1; then kind=deb
  elif command -v dnf >/dev/null 2>&1; then kind=rpm
  else stop "NOVA does not support this system yet. Supported systems are listed below." "Ubuntu 24.04 and 26.04, Debian 12 and 13, Amazon Linux 2023"
  fi

  plan | grep -v '^#'
  if [ "$yes" = 0 ]; then
    # The script itself may come through the standard input.
    if [ ! -r /dev/tty ] || ! (: < /dev/tty) 2>/dev/null; then
      stop "Nothing was changed." "There is no terminal for the question. Add --yes to accept this plan."
    fi
    printf 'Continue? [y/N] ' > /dev/tty
    read -r answer < /dev/tty || answer=n
    case "$answer" in y | Y | yes) ;; *) say "Nothing was changed."; exit 0 ;; esac
  fi

  lock=/run/nova-install.lock
  mkdir "$lock" 2>/dev/null || stop "Another installation of NOVA is running, so this one ends." \
    "If that is not the case, remove the folder $lock and start again."
  tmp=$(mktemp -d /tmp/nova-install.XXXXXX)
  trap finish EXIT
  trap 'exit 130' INT TERM HUP

  fetch "$NOVA_REPOSITORY/key.asc" "$tmp/key"
  if [ -n "$NOVA_KEY_SHA256" ]; then
    echo "$NOVA_KEY_SHA256  $tmp/key" | sha256sum -c - >/dev/null 2>&1 ||
      stop "The key of the package source is not the published one, so nothing was installed." \
        "Compare its fingerprint with the one on the project's page and report the difference."
  fi
  NOVA_SCRIPT_VERSION=$SCRIPT_VERSION
  NOVA_SCRIPT_SHA256=''
  if [ -f "$0" ]; then NOVA_SCRIPT_SHA256=$(sha256sum "$0" | cut -d' ' -f1); fi
  export NOVA_SCRIPT_VERSION NOVA_SCRIPT_SHA256
  "install_$kind"
}

main "$@"

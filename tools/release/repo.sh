#!/bin/sh
# Makes the package source from a folder with packages. Runs on Linux with
# apt-utils and, for rpm, createrepo_c. The key has to be in the gpg of the
# caller; it is never read from the project.
#   repo.sh PACKAGES OUT CHANNEL KEY-ID
set -eu
packages=$1 out=$2 channel=$3 key=$4
mkdir -p "$out/lists"
gpg --batch --yes --armor --export "$key" > "$out/key.asc"

if ls "$packages"/*.deb >/dev/null 2>&1; then
  mkdir -p "$out/deb/pool"
  cp "$packages"/*.deb "$out/deb/pool/"
  cd "$out/deb"
  for arch in amd64 arm64; do
    d=dists/$channel/main/binary-$arch
    mkdir -p "$d"
    apt-ftparchive --arch "$arch" packages pool > "$d/Packages"
    gzip -9nkf "$d/Packages"
  done
  rm -f "dists/$channel/Release" "dists/$channel/InRelease" "dists/$channel/Release.gpg"
  # Valid-Until lets apt refuse an old copy of the source.
  apt-ftparchive -o APT::FTPArchive::Release::Origin=NOVA -o APT::FTPArchive::Release::Label=NOVA \
    -o APT::FTPArchive::Release::Suite="$channel" -o APT::FTPArchive::Release::Codename="$channel" \
    -o APT::FTPArchive::Release::Architectures="amd64 arm64" -o APT::FTPArchive::Release::Components=main \
    release "dists/$channel" > Release.new
  sed -i "1i Valid-Until: $(date -Ru -d '+30 days' | sed 's/+0000/UTC/')" Release.new
  mv Release.new "dists/$channel/Release"
  gpg --batch --yes --local-user "$key" --clearsign --output "dists/$channel/InRelease" "dists/$channel/Release"
  gpg --batch --yes --local-user "$key" --armor --detach-sign --output "dists/$channel/Release.gpg" "dists/$channel/Release"
  cd - >/dev/null
fi

if ls "$packages"/*.rpm >/dev/null 2>&1 && command -v createrepo_c >/dev/null 2>&1; then
  mkdir -p "$out/rpm/pool"
  for f in "$packages"/*.rpm; do
    case "$f" in *_amd64.rpm) arch=x86_64 ;; *) arch=aarch64 ;; esac
    d="$out/rpm/$channel/$arch"
    mkdir -p "$d"
    cp "$f" "$d/"
    # The packages carry a signature of their own, because dnf checks each one.
    rpmsign --define "_gpg_name $key" --addsign "$d/$(basename "$f")" >/dev/null
    cp "$d/$(basename "$f")" "$out/rpm/pool/"
  done
  for d in "$out/rpm/$channel"/*; do
    createrepo_c --quiet "$d"
    gpg --batch --yes --local-user "$key" --armor --detach-sign --output "$d/repodata/repomd.xml.asc" "$d/repodata/repomd.xml"
  done
fi

#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export CGO_ENABLED=0
[[ "$(go env GOOS)/$(go env GOARCH)" == linux/amd64 ]] || { echo 'Use a Linux amd64 builder.' >&2; exit 1; }
mkdir -p build
stage=$(mktemp -d "$PWD/build/linux.XXXXXXXX")
app="$stage/HShell"
root="$stage/deb"
out="$PWD/build/linux"
mkdir -p "$app" "$root/DEBIAN" "$root/usr/bin" "$root/usr/lib" "$out"
go build -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w' -o "$app/hshell-core" ./linux/core
version=$("$app/hshell-core" --version)
echo "$version" > "$out/version.txt"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
python3 -I - "$version" <<'PY'
import json, pathlib, re, sys
version = sys.argv[1]
data = json.loads(pathlib.Path('winres/winres.json').read_text())['RT_VERSION']['#1']['0000']
assert data['fixed']['product_version'] == version + '.0'
assert data['info']['0804']['ProductVersion'] == version
assert re.search(r'\bversion\s*=\s*"([^"]+)"',pathlib.Path('native/window_windows.go').read_text()).group(1) == version
PY
install -m 755 linux/ui/hshell "$app/hshell"
install -m 644 linux/ui/*.py linux/ui/*.css linux/ui/*.svg linux/README.md native/assets/THIRD_PARTY_NOTICES.txt "$app/"
install -m 644 winres/icon.png "$app/hshell.png"
[[ "$("$app/hshell" --version)" == "$version" ]]
cp -a "$app" "$root/usr/lib/hshell"
ln -s ../lib/hshell/hshell "$root/usr/bin/hshell"
install -Dm644 linux/hshell.desktop "$root/usr/share/applications/hshell.desktop"
install -Dm644 winres/icon.png "$root/usr/share/icons/hicolor/256x256/apps/hshell.png"
cat > "$root/DEBIAN/control" <<EOF
Package: hshell
Version: $version
Section: net
Priority: optional
Architecture: amd64
Maintainer: HeGuanhao <119019103+HeGuanhao@users.noreply.github.com>
Depends: python3 (>= 3.9), python3-gi, gir1.2-gtk-3.0, gir1.2-vte-2.91 (>= 0.68), librsvg2-common
Recommends: fonts-noto-cjk
Homepage: https://github.com/HeGuanhao/HShell
Description: Native GTK SSH terminal and SFTP client
 Manage SSH connections, monitor Linux hosts and transfer files.
EOF
dpkg-deb --root-owner-group --build "$root" "$out/HShell-linux-amd64.deb"
tar --owner=0 --group=0 --numeric-owner -C "$stage" -czf "$out/HShell-linux-amd64.tar.gz" HShell
(cd "$out" && sha256sum HShell-linux-amd64.{deb,tar.gz} | tee SHA256SUMS.txt)
echo "HShell Linux x86_64 v$version"

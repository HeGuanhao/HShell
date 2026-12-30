#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
qa=$(mktemp -d "$PWD/build/linux-qa.XXXXXXXX")
export XDG_CONFIG_HOME="$qa/config" XDG_STATE_HOME="$qa/state" XDG_DATA_HOME="$qa/data"
export GDK_BACKEND=x11 NO_AT_BRIDGE=1 PYTHONDONTWRITEBYTECODE=1
mkdir -p "$qa"/{config,state,data,tmp} build/linux-shots
desktop-file-validate linux/hshell.desktop
(cd build/linux && sha256sum -c SHA256SUMS.txt)
deb=build/linux/HShell-linux-amd64.deb
[[ $(dpkg-deb -f "$deb" Architecture) == amd64 ]]
dpkg-deb -x "$deb" "$qa/extracted"
tar -xzf build/linux/HShell-linux-amd64.tar.gz -C "$qa"
diff -qr "$qa/HShell" "$qa/extracted/usr/lib/hshell"
[[ $("$qa/extracted/usr/bin/hshell" --version) == "$(dpkg-deb -f "$deb" Version)" ]]
go build -mod=readonly -o "$qa/server" ./linux/testdata/fixture
status=0
dbus-run-session -- xvfb-run -a -s '-screen 0 1440x960x24' timeout 120s /usr/bin/python3 -I linux/test_ui.py "$qa" "$PWD/build/linux-shots" || status=$?
go vet -mod=readonly ./internal/... ./linux/core
go test -mod=readonly -count=1 -p 2 ./internal/... ./linux/core
python3 -I -S tools/testdata/test_delete_tree.py
exit "$status"

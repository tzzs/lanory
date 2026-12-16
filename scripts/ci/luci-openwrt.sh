#!/bin/sh
# Usage: sh scripts/ci/luci-openwrt.sh /path/to/verified/dependencies [local-image]
# The directory must contain only the trusted OpenWrt x86_64 dependency IPKs.
set -eu
deps=$(cd "${1:?supply a directory of OpenWrt dependencies}" && pwd)
image=${2:-lanory-test-root:24.10.4}
cd "$(dirname "$0")/../.."
version=$(cat VERSION)
lab=$(mktemp -d)
trap 'rm -f "$lab/password" "$lab/hash"; rmdir "$lab"' EXIT
umask 077
openssl rand -hex 24 >"$lab/password"
openssl passwd -1 -stdin <"$lab/password" >"$lab/hash"
# No host mounts, published ports, image pulls, router credentials or real radios.
COPYFILE_DISABLE=1 tar -cf - scripts/ci/luci-session-test.sh \
    "dist/packages/lanory_${version}_x86_64.ipk" \
    "dist/packages/luci-app-lanory_${version}_all.ipk" \
    -C "$lab" password hash -C "$deps" . | \
docker run -i --rm --network none --platform linux/amd64 --pull never \
    --security-opt no-new-privileges --entrypoint /bin/sh "$image" -ec '
    mkdir -p /tmp/check /var/lock /var/run/ubus
    cd /tmp/check
    tar -xf -
    exec sh scripts/ci/luci-session-test.sh
'

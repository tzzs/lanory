#!/bin/sh
# Run only the passive discovery integration test on an existing amd64
# OpenWrt rootfs image. No container network, host sockets or hardware access.
set -eu
cd "$(dirname "$0")/../.."
image=${1:-lanory-test-root:24.10.4}
lab=$(mktemp -d)
trap 'rm -f "$lab/passive.test" "$lab/hostapd.phy0-ap0"; rmdir "$lab"' EXIT

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -p 2 -c -o "$lab/passive.test" ./internal/integration

# A real rpcd plugin implements only the read-only query on a synthetic AP.
cat >"$lab/hostapd.phy0-ap0" <<'PLUGIN'
#!/bin/sh
case "$1" in
    list) echo '{"get_clients":{}}' ;;
    call) [ "$2" = get_clients ] && exec /bin/cat /tmp/internal/discovery/wireless/testdata/clients.json ;;
    *) exit 1 ;;
esac
PLUGIN
chmod 755 "$lab/hostapd.phy0-ap0"

# Stream only the sanitized fixtures and test binary. This works without a
# shared host filesystem, including when Docker runs inside a Linux VM.
COPYFILE_DISABLE=1 tar -cf - fixtures/easepi-r1 internal/discovery/lldp/testdata \
  internal/discovery/wireless/testdata internal/discovery/mdns/testdata \
  -C "$lab" passive.test hostapd.phy0-ap0 | \
docker run -i --rm --network none --pull never --platform linux/amd64 \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  --tmpfs /tmp:rw,exec,nosuid,nodev --tmpfs /usr/libexec/rpcd:rw,exec,nosuid,nodev \
  -e LANORY_TEST_UBUS_LAB=1 --entrypoint /bin/sh "$image" -ec '
    cd /tmp
    tar -xf -
    test -s fixtures/easepi-r1/bridge-fdb.txt
    cp hostapd.phy0-ap0 /usr/libexec/rpcd/
    mkdir -p /var/lock internal/integration
    cd internal/integration
    socket=/tmp/lanory-lab.sock
    ubusd -s "$socket" &
    for i in 1 2 3 4 5; do
        [ -S "$socket" ] && break
        sleep 1
    done
    rpcd -s "$socket" &
    for i in 1 2 3 4 5; do
        if ubus -s "$socket" list "hostapd.*" 2>/dev/null | grep -qx "hostapd\.phy0-ap0"; then
            exec /tmp/passive.test -test.v -test.run "^TestPassiveDiscoveryReplay$"
        fi
        sleep 1
    done
    echo "rpcd did not publish the lab AP" >&2
    exit 1
'

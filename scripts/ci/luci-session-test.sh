#!/bin/sh
# Container-only half of luci-openwrt.sh. The synthetic board stands in for
# system.board, normally provided by procd when OpenWrt boots.
set -eu
test -e /.dockerenv && test "$PWD" = /tmp/check || exit 1
opkg install /tmp/check/*.ipk /tmp/check/dist/packages/*.ipk >install.log 2>&1 || {
    tail -25 install.log
    exit 1
}
mkdir -p /usr/libexec/rpcd /etc/lanory
cat >/usr/libexec/rpcd/system <<'EOF'
#!/bin/sh
case "$1" in
    list) echo '{"board":{}}' ;;
    call) echo '{"hostname":"local-test","release":{"version":"24.10.4"}}' ;;
esac
EOF
chmod +x /usr/libexec/rpcd/system
echo "isolated-test-token-only-for-local-luci" >/etc/lanory/token
for user in reader writer; do
    cat >>/etc/config/rpcd <<EOF

config login
    option username 'qa-$user'
    option password '$(cat hash)'
    list read 'luci-base'
    list read 'luci-app-lanory'
EOF
    if [ "$user" = writer ]; then
        echo "    list write 'luci-app-lanory'" >>/etc/config/rpcd
    fi
done
ubusd &
sleep 1
rpcd -s /var/run/ubus/ubus.sock &
uhttpd -f -h /www -x /cgi-bin -p 127.0.0.1:8080 &
sleep 1
url=http://127.0.0.1:8080/cgi-bin/luci/admin/services/lanory
expect() {
    want=$1
    shift
    code=$(curl -sS --max-time 10 -b cookies -c cookies -o body -D headers -w '%{http_code}' "$@")
    if [ "$code" != "$want" ]; then
        echo "$user expected HTTP $want, received $code" >&2
        exit 1
    fi
}
for user in reader writer; do
    : >cookies
    expect 302 -d "luci_username=qa-$user&luci_password=$(cat password)" "$url/overview"
    expect 200 "$url/overview"
    grep -q 'id="ln-standalone"' body
    if grep -Fqf /etc/lanory/token body; then exit 1; fi
    csrf=$(sed -n 's/.*URLSearchParams({ token: "\([^"]*\)".*/\1/p' body)
    test -n "$csrf"
    expect 403 -d 'token=invalid' "$url/session"
    expect 200 "$url/config"
    for field in mdns lldp wireless ssdp auto_probe; do grep -q "$field" body; done
    if [ "$user" = writer ]; then
        expect 200 -d "token=$csrf" "$url/session"
        grep -qi '^Cache-Control: no-store' headers
        test "$(jsonfilter -i body -e '@.token')" = "$(cat /etc/lanory/token)"
    else
        expect 403 -d "token=$csrf" "$url/session"
        if grep -Fqf /etc/lanory/token body; then exit 1; fi
    fi
    echo "LuCI $user login, settings, CSRF and session permissions passed"
done
(
    set +u
    . /lib/functions.sh
    . /etc/init.d/lanory
    uci set lanory.discovery.mdns=1
    uci set lanory.monitoring.auto_probe=0
    lanory_generate_config || test -s "$CONFIG_YAML"
    grep -q '^  mdns: true$' "$CONFIG_YAML"
    grep -q '^  auto_probe: false$' "$CONFIG_YAML"
)
opkg remove luci-app-lanory lanory
test ! -f /usr/lib/lua/luci/controller/lanory.lua
test ! -f /usr/bin/lanory

-- Licensed to the public under the MIT License.

local m, s, o

m = Map("lanory", translate("Lanory"),
	translate("Self-hosted home network topology and monitoring. " ..
		"Lanory only reads the router's state; it never changes network configuration."))

s = m:section(NamedSection, "main", "lanory", translate("Service"))
s.anonymous = true
s.addremove = false

o = s:option(Flag, "enabled", translate("Enable"),
	translate("Start Lanory on boot."))
o.default = "1"
o.rmempty = false

o = s:option(Value, "listen", translate("Listen address"),
	translate("Keep 0.0.0.0 for LAN access, or use 127.0.0.1 behind a reverse proxy."))
o.datatype = "ipaddr"
o.default = "0.0.0.0"

o = s:option(Value, "port", translate("Port"))
o.datatype = "port"
o.default = "8787"

o = s:option(Value, "base_path", translate("Base path"),
	translate("Optional URL prefix when mounted behind a reverse proxy, for example /lanory."))
o.placeholder = "/lanory"

o = s:option(Value, "data_dir", translate("Data directory"),
	translate("Where the database lives. Preserved across upgrades and uninstalls."))
o.datatype = "directory"
o.default = "/var/lib/lanory"

s = m:section(NamedSection, "discovery", "discovery", translate("Optional discovery"),
	translate("Read local observations only. Missing tools are reported in discovery status."))
s.addremove = false

local function discovery_flag(key, title, description)
	local flag = s:option(Flag, key, title, description)
	flag.default = "0"
	flag.rmempty = false
	return flag
end

discovery_flag("lldp", translate("LLDP neighbours"), translate("Requires lldpcli."))
discovery_flag("mdns", translate("Cached mDNS services"), translate("Requires avahi-browse."))
discovery_flag("wireless", translate("Local Wi-Fi clients"),
	translate("Reads local hostapd associations. Clients of a separate access point are not included."))
discovery_flag("ssdp", translate("SSDP announcements"),
	translate("Listen for multicast announcements on the selected LAN interface."))

o = s:option(Value, "ssdp_interface", translate("SSDP interface"))
o:depends("ssdp", "1")
o.default = "br-lan"
o.rmempty = false
function o.validate(self, value)
	if value and #value <= 15 and value:match("^[%w_.%-]+$") then return value end
	return nil, translate("Enter a local interface name such as br-lan.")
end

s = m:section(NamedSection, "monitoring", "monitoring", translate("Monitoring"))
s.addremove = false
o = s:option(Flag, "auto_probe", translate("Create ICMP probes for discovered devices"),
	translate("Disabling this setting keeps existing probes."))
o.default = "1"
o.rmempty = false

return m

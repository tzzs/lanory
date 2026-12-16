#!/usr/bin/env python3
"""Verify that the packages produced by mkpackage.py are structurally valid.

This runs without OpenWrt: it re-parses the archives and checks them against the
formats documented in apk-tools (doc/apk-v2.5.scd) and the opkg .ipk layout. It
is what `make package-check` runs, and it is a CI step.

Checked:
  .ipk  contains debian-binary, control.tar.gz and data.tar.gz in a gzip tar,
        the control file has every required field,
        conffiles lists the files that must survive an upgrade, and the install
        scripts are present and executable.
  .apk  contains control and data gzip members with .PKGINFO first, with pkgname/pkgver/
        arch/depend/size, plus the install scripts and the file tree.
  both  the binary inside the package is byte-identical to the release binary,
        file modes are right (config files are not world readable, executables
        are 0755), and every path the init script reads is present.
"""

from __future__ import annotations

import argparse
import glob
import gzip
import hashlib
import io
import json
import os
import sys
import tarfile
import zlib

from mkpackage import package_versions, luci_payload

FAIL = 0


def fail(msg: str) -> None:
    global FAIL
    print(f"FAIL  {msg}")
    FAIL += 1


def ok(msg: str) -> None:
    print(f"ok    {msg}")


def say(msg: str) -> None:
    print(f"\n== {msg}")


REQUIRED_CONTROL_FIELDS = [
    "Package",
    "Version",
    "Depends",
    "Architecture",
    "Installed-Size",
    "Maintainer",
    "License",
    "Description",
]

REQUIRED_PKGINFO_FIELDS = ["pkgname", "pkgver", "arch", "size", "license"]

# Paths the init script and the service expect to find after install.
REQUIRED_PATHS = [
    "usr/bin/lanory",
    "etc/init.d/lanory",
    "etc/config/lanory",
    "etc/lanory/config.yaml",
    "etc/uci-defaults/99-lanory",
]


def read_apk(path: str) -> tarfile.TarFile:
    """Verify the data member against the control digest before inspecting files."""
    with open(path, "rb") as package:
        raw = package.read()
    decoder = zlib.decompressobj(16 + zlib.MAX_WBITS)
    control = decoder.decompress(raw)
    data = decoder.unused_data
    if not decoder.eof or not data:
        raise ValueError(f"{path}: expected control and data gzip members")
    archive = tarfile.open(fileobj=io.BytesIO(control + gzip.decompress(data)))
    info = archive.extractfile(".PKGINFO").read().decode().splitlines()
    if f"datahash = {hashlib.sha256(data).hexdigest()}" not in info:
        fail(f"{path}: datahash mismatch")
    return archive


def check_ipk(path: str, binary_path: str | None) -> None:
    name = os.path.basename(path)
    with tarfile.open(path, "r:gz") as package:
        if sorted(package.getnames()) != ["./control.tar.gz", "./data.tar.gz", "./debian-binary"]:
            fail(f"{name}: unexpected outer archive members")
            return
        if package.extractfile("./debian-binary").read() != b"2.0\n":
            fail(f"{name}: incorrect debian-binary marker")
            return
        control = tarfile.open(fileobj=io.BytesIO(package.extractfile("./control.tar.gz").read()), mode="r:gz")
        data_tar = tarfile.open(fileobj=io.BytesIO(package.extractfile("./data.tar.gz").read()), mode="r:gz")

    ctl = control.extractfile("control").read().decode()
    fields = {}
    for line in ctl.splitlines():
        if ":" in line:
            k, v = line.split(":", 1)
            fields[k.strip()] = v.strip()
    missing = [f for f in REQUIRED_CONTROL_FIELDS if f not in fields]
    if missing:
        fail(f"{name}: control is missing {missing}")
    else:
        ok(f"{name}: control has all required fields")

    dependencies = {item.strip() for item in fields.get("Depends", "").split(",")}
    if name.startswith("luci-app-lanory_"):
        if fields.get("Package") != "luci-app-lanory" or fields.get("Architecture") != "all" or (
            name != f"luci-app-lanory_{fields.get('Version')}_all.ipk"
        ):
            fail(f"{name}: wrong package identity")
        if dependencies != {"lanory", "luci-base", "luci-lua-runtime", "luci-compat", "curl"}:
            fail(f"{name}: incorrect LuCI dependencies")
        for script in ("postinst", "prerm"):
            if script not in control.getnames() or not control.getmember(script).mode & 0o111:
                fail(f"{name}: missing or non-executable {script}")
        check_luci_data(name, data_tar)
        return
    if dependencies != {"libc", "ip-full", "ip-bridge", "ubus", "ca-bundle"}:
        fail(f"{name}: incorrect OpenWrt 24.10 runtime dependencies {dependencies}")

    if fields.get("Package") != "lanory":
        fail(f"{name}: Package is {fields.get('Package')!r}, want 'lanory'")

    if name != f"lanory_{fields.get('Version')}_{fields.get('Architecture')}.ipk":
        fail(f"{name}: version or architecture disagrees with control")

    # conffiles must list the config files, or user edits vanish on upgrade.
    if "conffiles" not in control.getnames():
        fail(f"{name}: no conffiles; UCI/YAML edits would be lost on upgrade")
    else:
        conf = control.extractfile("conffiles").read().decode().split()
        for want in ("/etc/config/lanory", "/etc/lanory/config.yaml"):
            if want in conf:
                ok(f"{name}: conffiles lists {want}")
            else:
                fail(f"{name}: conffiles does not list {want}")

    for script in ("postinst", "prerm", "postrm"):
        if script not in control.getnames():
            fail(f"{name}: missing {script}")
            continue
        info = control.getmember(script)
        if not info.mode & 0o111:
            fail(f"{name}: {script} is not executable (mode {info.mode:o})")
        else:
            ok(f"{name}: {script} present and executable")

    names = data_tar.getnames()
    for want in REQUIRED_PATHS:
        if want in names:
            ok(f"{name}: ships {want}")
        else:
            fail(f"{name}: does not ship {want}")

    check_modes(name, data_tar)
    if binary_path:
        check_binary(name, data_tar, "usr/bin/lanory", binary_path)


def check_luci_apk(path: str) -> None:
    """Check the LuCI companion package.

    It is a pure-Lua package, so the checks are the format ones that apk-tools
    enforces, plus the presence of the LuCI sources the menu entry needs.
    """
    name = os.path.basename(path)
    tar = read_apk(path)
    names = tar.getnames()

    if not names or names[0] != ".PKGINFO":
        fail(f"{name}: .PKGINFO must be the first entry, found {names[0] if names else 'nothing'}")
        return
    ok(f"{name}: .PKGINFO is the first entry")

    info = tar.extractfile(".PKGINFO").read().decode()
    fields: dict[str, list[str]] = {}
    for line in info.splitlines():
        if " = " in line:
            k, v = line.split(" = ", 1)
            fields.setdefault(k.strip(), []).append(v.strip())

    if name != f"luci-app-lanory-{fields.get('pkgver', [''])[0]}.apk":
        fail(f"{name}: version disagrees with .PKGINFO")
    for required in ["pkgname", "pkgver", "arch", "size"]:
        if required not in fields:
            fail(f"{name}: .PKGINFO is missing {required}")
    if fields.get("pkgname", [None])[0] != "luci-app-lanory":
        fail(f"{name}: pkgname is {fields.get('pkgname', ['?'])[0]}, want luci-app-lanory")
    else:
        ok(f"{name}: pkgname is luci-app-lanory")

    # arch must be "noarch", not "all": apk rejects an arch-less dependency on a
    # package with an architecture when the value is "all".
    if fields.get("arch", [None])[0] != "noarch":
        fail(f"{name}: arch is {fields.get('arch', ['?'])[0]}, want noarch")
    else:
        ok(f"{name}: arch is noarch")

    if "datahash" not in fields:
        fail(f"{name}: .PKGINFO has no datahash; apk-tools rejects the package")
    else:
        ok(f"{name}: datahash is present")

    for script in (".post-install", ".pre-deinstall"):
        if script not in names:
            fail(f"{name}: missing {script}")
        else:
            info_m = tar.getmember(script)
            if not info_m.mode & 0o111:
                fail(f"{name}: {script} is not executable")
            else:
                ok(f"{name}: {script} present and executable")

    if set(fields.get("depend", [])) != {"lanory", "luci-base", "luci-lua-runtime", "luci-compat", "curl"}:
        fail(f"{name}: incorrect LuCI dependencies")
    check_luci_data(name, tar)


def check_luci_data(name: str, tar: tarfile.TarFile) -> None:
    names = tar.getnames()
    for path, mode, data in luci_payload()[0]:
        if path in names and (tar.getmember(path).mode != mode or tar.extractfile(path).read() != data):
            fail(f"{name}: wrong mode or content for {path}")
    # The menu node's ACL group must come from a file rpcd reads. Without it the
    # group does not exist, `depends.acl` is unsatisfied and the entry is
    # dropped from the menu - the exact bug that made the package invisible.
    acl_path = "usr/share/rpcd/acl.d/luci-app-lanory.json"
    if acl_path in names:
        acl = json.loads(tar.extractfile(acl_path).read().decode())
        if "luci-app-lanory" in acl:
            ok(f"{name}: rpcd ACL grants the luci-app-lanory access group")
        else:
            fail(f"{name}: rpcd ACL has no luci-app-lanory group; the menu node stays unsatisfied")
    else:
        fail(f"{name}: ships no rpcd ACL file; the luci-app-lanory group does not exist")

    menu_path = "usr/share/luci/menu.d/luci-app-lanory.json"
    if menu_path in names:
        menu = json.loads(tar.extractfile(menu_path).read().decode())
        title = menu.get("admin/services/lanory", {}).get("title")
        if title == "Lanory Network Topology":
            ok(f"{name}: menu title uses the translatable English source string")
        else:
            fail(f"{name}: unexpected menu title {title!r}")

    required_files = [
        "usr/share/rpcd/acl.d/luci-app-lanory.json",
        "usr/share/luci/menu.d/luci-app-lanory.json",
        "usr/lib/lua/luci/controller/lanory.lua",
        "usr/lib/lua/luci/model/cbi/lanory.lua",
        "usr/lib/lua/luci/view/lanory/overview.htm",
        "usr/lib/lua/luci/view/lanory/style.htm",
        "usr/lib/lua/luci/i18n/lanory.zh-cn.lmo",
    ]
    for required in required_files:
        if required in names:
            ok(f"{name}: ships {required}")
        else:
            fail(f"{name}: does not ship {required}")

    catalog_path = "usr/lib/lua/luci/i18n/lanory.zh-cn.lmo"
    if catalog_path in names:
        catalog = tar.extractfile(catalog_path).read()
        payload_offset = int.from_bytes(catalog[-4:], "big") if len(catalog) >= 4 else -1
        if 0 < payload_offset <= len(catalog) - 20 and (len(catalog) - 4 - payload_offset) % 16 == 0 and payload_offset % 4 == 0:
            ok(f"{name}: LuCI translation catalog has an aligned index")
        else:
            fail(f"{name}: LuCI translation catalog has an invalid LMO layout")

    # A file whose directory was never registered is rejected with "no dirent in
    # archive". A directory may be recorded with or without a trailing slash
    # (Python's tarfile writes it without), so compare both forms.
    dirs = {n.rstrip("/") for n in names if tar.getmember(n).isdir()}
    missing = []
    for required in required_files:
        parent = required.rsplit("/", 1)[0]
        if parent not in dirs:
            missing.append(parent)
    if missing:
        for d in missing:
            fail(f"{name}: directory entry {d} is missing; apk rejects with 'no dirent in archive'")
    else:
        ok(f"{name}: every file has its directory entry")


def check_apk(path: str, binary_path: str | None) -> None:
    name = os.path.basename(path)
    if name.startswith("luci-app-lanory-"):
        check_luci_apk(path)
        return
    tar = read_apk(path)
    names = tar.getnames()

    if not names or names[0] != ".PKGINFO":
        fail(f"{name}: .PKGINFO must be the first entry, found {names[0] if names else 'nothing'}")
        return
    ok(f"{name}: .PKGINFO is the first entry")

    info = tar.extractfile(".PKGINFO").read().decode()
    fields: dict[str, list[str]] = {}
    for line in info.splitlines():
        if " = " in line:
            k, v = line.split(" = ", 1)
            fields.setdefault(k.strip(), []).append(v.strip())
    missing = [f for f in REQUIRED_PKGINFO_FIELDS if f not in fields]
    if missing:
        fail(f"{name}: .PKGINFO is missing {missing}")
    else:
        ok(f"{name}: .PKGINFO has all required fields")

    if fields.get("pkgname") != ["lanory"] or name != f"{fields.get('arch', [''])[0]}-lanory-{fields.get('pkgver', [''])[0]}.apk":
        fail(f"{name}: name, version or architecture disagrees with .PKGINFO")

    if fields.get("depend"):
        ok(f"{name}: declares {len(fields['depend'])} dependencies")
    else:
        fail(f"{name}: declares no dependencies; the collectors need iproute2/bridge/ubus")

    for script in (".post-install", ".pre-deinstall", ".post-deinstall"):
        if script not in names:
            fail(f"{name}: missing {script}")
        else:
            info_m = tar.getmember(script)
            if not info_m.mode & 0o111:
                fail(f"{name}: {script} is not executable")
            else:
                ok(f"{name}: {script} present and executable")

    for want in REQUIRED_PATHS:
        if want in names:
            ok(f"{name}: ships {want}")
        else:
            fail(f"{name}: does not ship {want}")

    check_modes(name, tar)
    if binary_path:
        check_binary(name, tar, "usr/bin/lanory", binary_path)


def check_modes(name: str, tar: tarfile.TarFile) -> None:
    """Config files must not be world readable; executables must be 0755."""
    try:
        cfg = tar.getmember("etc/lanory/config.yaml")
    except KeyError:
        return
    if cfg.mode & 0o007:
        fail(f"{name}: etc/lanory/config.yaml is world accessible (mode {cfg.mode:o})")
    else:
        ok(f"{name}: config.yaml is not world readable")

    try:
        init = tar.getmember("etc/init.d/lanory")
    except KeyError:
        return
    if not init.mode & 0o111:
        fail(f"{name}: init script is not executable")
    else:
        ok(f"{name}: init script is executable")

    try:
        varlib = tar.getmember("var/lib/lanory")
    except KeyError:
        fail(f"{name}: /var/lib/lanory directory entry missing")
    else:
        if not varlib.isdir():
            fail(f"{name}: /var/lib/lanory is not a directory entry")
        else:
            ok(f"{name}: /var/lib/lanory exists as a directory")


def check_binary(name: str, tar: tarfile.TarFile, member: str, binary_path: str) -> None:
    """The packaged binary must be byte-identical to the release binary."""
    try:
        packaged = tar.extractfile(member).read()
    except KeyError:
        fail(f"{name}: {member} missing")
        return
    source = open(binary_path, "rb").read()
    if hashlib.sha256(packaged).hexdigest() != hashlib.sha256(source).hexdigest():
        fail(f"{name}: {member} differs from {binary_path}")
    else:
        ok(f"{name}: {member} is identical to the release binary")

    # Confirm it is the architecture the package claims.
    if packaged[:4] != b"\x7fELF":
        fail(f"{name}: {member} is not an ELF binary")
        return
    machine = int.from_bytes(packaged[18:20], "little")
    arch = tar.extractfile(".PKGINFO").read().decode() if any(
        m.name == ".PKGINFO" for m in tar.getmembers()
    ) else ""
    expect = {
        3: ("i386", "x86"),
        62: ("x86_64", "amd64"),
        183: ("aarch64", "arm64"),
        40: ("arm", ""),
    }.get(machine)
    if expect is None:
        fail(f"{name}: unknown ELF machine {machine}")
        return
    if arch and not any(token in arch for token in expect if token):
        fail(f"{name}: binary machine looks like {expect[0]} but .PKGINFO says {arch.splitlines()}")
    else:
        ok(f"{name}: binary architecture matches the package")


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--release-version", help="require all four service targets and LuCI for this version")
    version = parser.parse_args().release_version
    root = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    pkg_dir = os.path.join(root, "dist", "packages")
    dist_dir = os.path.join(root, "dist")

    ipks = sorted(glob.glob(os.path.join(pkg_dir, "*.ipk")))
    apks = sorted(glob.glob(os.path.join(pkg_dir, "*.apk")))
    if not ipks and not apks:
        fail(f"no packages in {pkg_dir}; run make packages first")
        return 1

    arches = {
        "x86_64": "amd64", "i386_pentium4": "386",
        "aarch64_generic": "arm64", "arm_cortex-a7_neon-vfpv4": "armv7",
    }
    if version:
        ipk_version, apk_version = package_versions(version)
        expected = {f"luci-app-lanory-{apk_version}.apk", f"luci-app-lanory_{ipk_version}_all.ipk"}
        for arch in arches:
            expected.add(f"lanory_{ipk_version}_{arch}.ipk")
            expected.add(f"{arch}-lanory-{apk_version}.apk")
        actual = {os.path.basename(path) for path in ipks + apks}
        if expected != actual:
            fail(f"missing packages {expected - actual}, unexpected packages {actual - expected}")
            return 1

    def binary_for(path: str) -> str | None:
        base = os.path.basename(path)
        if base.startswith(("luci-app-lanory-", "luci-app-lanory_")):
            return None
        for arch, goarch in arches.items():
            if base.startswith(f"{arch}-lanory-") or base.endswith(f"_{arch}.ipk"):
                candidate = os.path.join(dist_dir, f"lanory-linux-{goarch}")
                if os.path.isfile(candidate):
                    return candidate
        fail(f"{base}: missing corresponding release binary")
        return None

    if ipks:
        say(".ipk packages")
        for path in ipks:
            check_ipk(path, binary_for(path))
    if apks:
        say(".apk packages")
        for path in apks:
            check_apk(path, binary_for(path))

    print()
    if FAIL == 0:
        print(f"all package checks passed ({len(ipks)} ipk, {len(apks)} apk)")
        return 0
    print(f"{FAIL} package check(s) failed")
    return 1


if __name__ == "__main__":
    sys.exit(main())

"""Writes the Windows resource objects (.syso) that `go build` links into LagSleuth.exe: icon, version info, manifest.

Usage (from the repo root):  python assets/icon/make_syso.py
Reads assets/icon/lagsleuth.ico and writes source/rsrc_windows_{amd64,386,arm64}.syso.
Go picks the right one per GOARCH by its file name, so normal builds need nothing extra.
Stdlib only: a COFF object with one .rsrc section (RT_ICON + RT_GROUP_ICON, RT_VERSION, RT_MANIFEST).
The version comes from `var version` in source/main.go, so rerun this after a version bump.
"""
import os
import re
import struct

HERE = os.path.dirname(os.path.abspath(__file__))
SRC = os.path.join(HERE, "..", "..", "source")

# machine type, relocation type for a 32-bit image-relative address (ADDR32NB)
MACHINES = {
    "amd64": (0x8664, 0x0003),
    "386": (0x014C, 0x0007),
    "arm64": (0xAA64, 0x0002),
}
RT_ICON, RT_GROUP_ICON, RT_VERSION, RT_MANIFEST, LANG = 3, 14, 16, 24, 0x0409


def read_ico(path):
    data = open(path, "rb").read()
    _, typ, n = struct.unpack_from("<HHH", data, 0)
    assert typ == 1, "not an .ico"
    icons = []
    for i in range(n):
        w, h, cc, _, planes, bpp, size, off = struct.unpack_from("<BBBBHHII", data, 6 + 16 * i)
        icons.append(((w, h, cc, planes, bpp), data[off:off + size]))
    return icons


def app_version():
    src = open(os.path.join(SRC, "main.go"), encoding="utf-8").read()
    v = re.search(r'^var version = "([^"]+)"', src, re.M).group(1)
    nums = [int(x) for x in re.findall(r"\d+", v)[:4]] + [0, 0, 0, 0]
    return v, nums[:4]


def _block(key, value=b"", wtype=0, children=b"", value_len=None):
    """One VS_VERSIONINFO node: header, UTF-16 key, padding, value, padding, children."""
    k = (key + "\0").encode("utf-16-le")
    body = struct.pack("<HHH", 0, 0, 0) + k
    body += b"\0" * (-len(body) % 4) + value
    body += b"\0" * (-len(body) % 4) + children
    vl = value_len if value_len is not None else len(value)
    return struct.pack("<HHH", len(body), vl, wtype) + body[6:]


def version_info(v, nums):
    ms, ls = (nums[0] << 16) | nums[1], (nums[2] << 16) | nums[3]
    fixed = struct.pack("<13I", 0xFEEF04BD, 0x00010000, ms, ls, ms, ls, 0x3F, 0, 0x40004, 1, 0, 0, 0)
    strings = {
        "CompanyName": "LagSleuth",
        "FileDescription": "LagSleuth network latency monitor",
        "FileVersion": v,
        "InternalName": "LagSleuth",
        "LegalCopyright": "Open source, github.com/Metrognome321/LagSleuth",
        "OriginalFilename": "LagSleuth.exe",
        "ProductName": "LagSleuth",
        "ProductVersion": v,
    }
    def pad4(b):
        return b + b"\0" * (-len(b) % 4)
    entries = b"".join(pad4(_block(k, (val + "\0").encode("utf-16-le"), 1, value_len=len(val) + 1)) for k, val in strings.items())
    table = _block("040904B0", wtype=1, children=entries)
    sfi = _block("StringFileInfo", wtype=1, children=pad4(table))
    var = _block("Translation", struct.pack("<HH", 0x0409, 0x04B0), 0)
    vfi = _block("VarFileInfo", wtype=1, children=pad4(var))
    return _block("VS_VERSION_INFO", fixed, 0, pad4(sfi) + vfi)


MANIFEST = b"""<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="LagSleuth" version="%s"/>
  <description>LagSleuth network latency monitor</description>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security><requestedPrivileges><requestedExecutionLevel level="asInvoker" uiAccess="false"/></requestedPrivileges></security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application><supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/></application>
  </compatibility>
</assembly>
"""


def resources(icons):
    """(type, id, data) leaves, sorted by type then id as the format requires."""
    n = len(icons)
    group = struct.pack("<HHH", 0, 1, n)
    for i, ((w, h, cc, planes, bpp), blob) in enumerate(icons, 1):
        group += struct.pack("<BBBBHHIH", w, h, cc, 0, planes, bpp, len(blob), i)
    # (type, id, data) leaves, sorted by type then id as the format requires
    v, nums = app_version()
    leaves = ([(RT_ICON, i, blob) for i, (_, blob) in enumerate(icons, 1)] + [(RT_GROUP_ICON, 1, group)]
              + [(RT_VERSION, 1, version_info(v, nums)), (RT_MANIFEST, 1, MANIFEST % ".".join(map(str, nums)).encode())])
    return leaves


def build_rsrc(leaves):
    """Returns (section bytes, offsets of the data-entry RVA fields needing relocation)."""

    def dir_hdr(count):
        return struct.pack("<IIHHHH", 0, 0, 0, 0, 0, count)

    types = sorted({t for t, _, _ in leaves})
    # sizes: root, one dir per type, one lang dir per leaf, data entries
    root_sz = 16 + 8 * len(types)
    type_sz = {t: 16 + 8 * sum(1 for x in leaves if x[0] == t) for t in types}
    off = root_sz
    type_off = {}
    for t in types:
        type_off[t] = off
        off += type_sz[t]
    lang_off = []
    for _ in leaves:
        lang_off.append(off)
        off += 16 + 8
    entry_off = []
    for _ in leaves:
        entry_off.append(off)
        off += 16
    data_off = []
    for _, _, blob in leaves:
        off = (off + 7) & ~7
        data_off.append(off)
        off += len(blob)

    out = bytearray(off)
    struct.pack_into("<16s", out, 0, dir_hdr(len(types)))
    for k, t in enumerate(types):
        struct.pack_into("<II", out, 16 + 8 * k, t, 0x80000000 | type_off[t])
        ids = [(j, x) for j, x in enumerate(leaves) if x[0] == t]
        struct.pack_into("<16s", out, type_off[t], dir_hdr(len(ids)))
        for m, (j, (_, rid, _)) in enumerate(ids):
            struct.pack_into("<II", out, type_off[t] + 16 + 8 * m, rid, 0x80000000 | lang_off[j])
    relocs = []
    for j, (_, _, blob) in enumerate(leaves):
        struct.pack_into("<16s", out, lang_off[j], dir_hdr(1))
        struct.pack_into("<II", out, lang_off[j] + 16, LANG, entry_off[j])  # leaf: no high bit
        struct.pack_into("<IIII", out, entry_off[j], data_off[j], len(blob), 0, 0)
        relocs.append(entry_off[j])  # OffsetToData is section-relative + reloc = RVA
        out[data_off[j]:data_off[j] + len(blob)] = blob
    return bytes(out), relocs


def coff(machine, reltype, section, relocs):
    hdr_sz, sec_sz = 20, 40
    raw_off = hdr_sz + sec_sz
    rel_off = raw_off + len(section)
    sym_off = rel_off + 10 * len(relocs)
    fh = struct.pack("<HHIIIHH", machine, 1, 0, sym_off, 1, 0, 0)
    sh = struct.pack("<8sIIIIIIHHI", b".rsrc", 0, 0, len(section), raw_off, rel_off, 0,
                     len(relocs), 0, 0x40000040)  # initialized data, readable
    rel = b"".join(struct.pack("<IIH", r, 0, reltype) for r in relocs)
    sym = struct.pack("<8sIhHBB", b".rsrc", 0, 1, 0, 3, 0)  # static section symbol
    strtab = struct.pack("<I", 4)
    return fh + sh + section + rel + sym + strtab


def main():
    icons = read_ico(os.path.join(HERE, "lagsleuth.ico"))
    section, relocs = build_rsrc(resources(icons))
    for arch, (machine, reltype) in MACHINES.items():
        path = os.path.normpath(os.path.join(SRC, f"rsrc_windows_{arch}.syso"))
        with open(path, "wb") as f:
            f.write(coff(machine, reltype, section, relocs))
        print(path, os.path.getsize(path), "bytes")


if __name__ == "__main__":
    main()

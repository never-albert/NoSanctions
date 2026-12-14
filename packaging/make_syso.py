#!/usr/bin/env python3
"""Generate rsrc_windows_amd64.syso from packaging/icon.ico for Go Windows builds."""
import os
import struct
import sys


def build_rsrc_syso(ico_path: str, out_path: str) -> None:
    with open(ico_path, "rb") as f:
        ico = f.read()

    reserved, ico_type, count = struct.unpack_from("<HHH", ico, 0)
    if reserved != 0 or ico_type != 1 or count < 1:
        raise ValueError("Invalid ICO file")

    entries = []
    grp_data = bytearray(struct.pack("<HHH", 0, 1, count))
    for i in range(count):
        w, h, colors, res, planes, bpp, size, offset = struct.unpack_from("<BBBBHHII", ico, 6 + i * 16)
        img_bytes = ico[offset : offset + size]
        icon_id = i + 1
        entries.append((icon_id, img_bytes))
        grp_data.extend(struct.pack("<BBBBHHIH", w, h, colors, res, planes, bpp, size, icon_id))

    # Resource directory tree:
    # Root (2 types: RT_ICON=3, RT_GROUP_ICON=14)
    #   Type 3 (count icons) -> Name (icon_id) -> Lang (1033) -> DataEntry
    #   Type 14 (1 group)    -> Name (1)       -> Lang (1033) -> DataEntry
    def dir_hdr(n_entries: int) -> bytes:
        return struct.pack("<IIHHHH", 0, 0, 0, 0, 0, n_entries)

    def dir_ent(ident: int, offset: int, is_dir: bool) -> bytes:
        return struct.pack("<II", ident, offset | (0x80000000 if is_dir else 0))

    rsrc = bytearray()
    # Reserve space for tree; we'll compute offsets deterministically:
    # Level 0: root dir (16 + 2*8 = 32)
    off_root = 0
    off_t3 = 32
    off_t14 = off_t3 + 16 + count * 8
    off_names_t3 = off_t14 + 16 + 1 * 8  # each has 1 lang entry: 16 + 8 = 24 bytes
    off_name_t14 = off_names_t3 + count * 24
    off_data_entries = off_name_t14 + 24
    total_data_entries = count + 1
    off_payload = off_data_entries + total_data_entries * 16

    rsrc.extend(dir_hdr(2))
    rsrc.extend(dir_ent(3, off_t3, True))
    rsrc.extend(dir_ent(14, off_t14, True))

    # Type 3 dir
    rsrc.extend(dir_hdr(count))
    for i, (icon_id, _) in enumerate(entries):
        rsrc.extend(dir_ent(icon_id, off_names_t3 + i * 24, True))

    # Type 14 dir
    rsrc.extend(dir_hdr(1))
    rsrc.extend(dir_ent(1, off_name_t14, True))

    # Name dirs for Type 3 -> DataEntry index i
    for i in range(count):
        rsrc.extend(dir_hdr(1))
        rsrc.extend(dir_ent(0x0409, off_data_entries + i * 16, False))

    # Name dir for Type 14 -> DataEntry index count
    rsrc.extend(dir_hdr(1))
    rsrc.extend(dir_ent(0x0409, off_data_entries + count * 16, False))

    # Data entries + payloads
    payloads = bytearray()
    relocs = []
    for i, (_, img_bytes) in enumerate(entries):
        data_rva = off_payload + len(payloads)
        relocs.append(len(rsrc))  # offset of OffsetToData within .rsrc
        rsrc.extend(struct.pack("<IIII", data_rva, len(img_bytes), 0, 0))
        payloads.extend(img_bytes)
        while len(payloads) % 4:
            payloads.append(0)

    grp_rva = off_payload + len(payloads)
    relocs.append(len(rsrc))
    rsrc.extend(struct.pack("<IIII", grp_rva, len(grp_data), 0, 0))
    payloads.extend(grp_data)
    while len(payloads) % 4:
        payloads.append(0)

    rsrc.extend(payloads)

    # COFF file layout: FileHeader(20) + SectionHeader(40) + rsrc + relocs + symtab(18) + strtab(4)
    ptr_raw = 60
    ptr_reloc = ptr_raw + len(rsrc)
    ptr_sym = ptr_reloc + len(relocs) * 10

    coff = bytearray()
    # IMAGE_FILE_HEADER (AMD64 = 0x8664)
    coff.extend(struct.pack("<HHIIIHH", 0x8664, 1, 0, ptr_sym, 1, 0, 0))
    # IMAGE_SECTION_HEADER (.rsrc)
    coff.extend(struct.pack("<8sIIIIIIHHI", b".rsrc\x00\x00\x00", 0, 0, len(rsrc), ptr_raw, ptr_reloc, 0, len(relocs), 0, 0x40000040))
    coff.extend(rsrc)
    for r_off in relocs:
        coff.extend(struct.pack("<IIH", r_off, 0, 3))  # IMAGE_REL_AMD64_ADDR32NB = 3
    # Symbol 0: .rsrc static section symbol (18 bytes)
    coff.extend(struct.pack("<8sIhHBB", b".rsrc\x00\x00\x00", 0, 1, 0, 3, 0))
    coff.extend(struct.pack("<I", 4))  # empty string table

    with open(out_path, "wb") as f:
        f.write(coff)


if __name__ == "__main__":
    root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    ico_p = sys.argv[1] if len(sys.argv) > 1 else os.path.join(root, "packaging", "icon.ico")
    out_p = sys.argv[2] if len(sys.argv) > 2 else os.path.join(root, "rsrc_windows_amd64.syso")
    build_rsrc_syso(ico_p, out_p)
    print(f"Generated {out_p} from {ico_p}")

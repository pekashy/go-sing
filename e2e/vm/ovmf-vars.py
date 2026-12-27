#!/usr/bin/env python3
"""Writes an empty UEFI variable store for the 4 MB x86 OVMF firmware.

Some QEMU packages ship the firmware code without the matching variable store.
OVMF repairs the outer volume header of a blank store but then stops at the
missing variable-store header inside it, so both are written here; the layout is
the one in edk2's OvmfPkg/VarStore.fdf.inc.

usage: ovmf-vars.py <file>
"""
import struct
import sys
import uuid

STORE_SIZE = 0x84000  # variables, event log, and the two fault-tolerant-write areas
VARIABLE_AREA = 0x40000
BLOCK_SIZE = 0x1000
VOLUME_HEADER_SIZE = 0x48

SYSTEM_NV_DATA_FV = uuid.UUID("fff12b8d-7696-4c8b-a985-2747075b4f50")
AUTHENTICATED_VARIABLE = uuid.UUID("aaf32c78-947b-439a-a180-2e144ec37792")


def main(path):
    volume = bytearray(VOLUME_HEADER_SIZE)
    volume[16:32] = SYSTEM_NV_DATA_FV.bytes_le
    struct.pack_into("<Q4sIHHHBB", volume, 32, STORE_SIZE, b"_FVH", 0x00040C36, VOLUME_HEADER_SIZE, 0, 0, 0, 2)
    struct.pack_into("<IIII", volume, 56, STORE_SIZE // BLOCK_SIZE, BLOCK_SIZE, 0, 0)
    # The header's 16-bit words must add up to zero.
    words = struct.unpack("<%dH" % (VOLUME_HEADER_SIZE // 2), bytes(volume))
    struct.pack_into("<H", volume, 50, -sum(words) & 0xFFFF)

    formatted, healthy = 0x5A, 0xFE
    variables = AUTHENTICATED_VARIABLE.bytes_le + struct.pack(
        "<IBBHI", VARIABLE_AREA - VOLUME_HEADER_SIZE, formatted, healthy, 0, 0)

    store = bytearray(b"\xff" * STORE_SIZE)
    store[:VOLUME_HEADER_SIZE] = volume
    store[VOLUME_HEADER_SIZE:VOLUME_HEADER_SIZE + len(variables)] = variables
    with open(path, "wb") as output:
        output.write(store)


if __name__ == "__main__":
    if len(sys.argv) != 2:
        print(__doc__, file=sys.stderr)
        sys.exit(2)
    main(sys.argv[1])

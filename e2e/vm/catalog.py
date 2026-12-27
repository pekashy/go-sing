#!/usr/bin/env python3
"""Prints "<file name> <sha1> <url>" of the en-us Windows Pro image for one
architecture, from the products.xml of Microsoft's Media Creation Tool catalog.

usage: catalog.py <products.xml> <ARM64|x64>
"""
import sys
import xml.etree.ElementTree as ET


def main(path, arch):
    for node in ET.parse(path).getroot().iter("File"):
        entry = {child.tag: (child.text or "") for child in node}
        wanted = (arch, "en-us", "Professional")
        if (entry.get("Architecture"), entry.get("LanguageCode"), entry.get("Edition")) == wanted:
            print(entry["FileName"], entry["Sha1"], entry["FilePath"])
            return 0
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1], sys.argv[2]))

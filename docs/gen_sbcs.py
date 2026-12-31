"""Run python3 docs/gen_sbcs.py [directory of cached ICU mappings] from repo root."""
import hashlib
import pathlib
import re
import sys
import urllib.request

release = "https://raw.githubusercontent.com/unicode-org/icu/release-76-1/icu4c/source/data/mappings/"
sources = {
    "ibm-273_P100-1995": "64d89b4eabd7b77ae9bdef296998a8c7b31741e43541be0dfd6d0d72b9199a35",
    "ibm-277_P100-1995": "d3f634be4182eb2c5855f6537b55a7695ad104f6f6002276d30ed1b6f86301c3",
    "ibm-278_P100-1995": "faf829f226d7ea18120ce32ddf590bfca877aba776faf93f81444155df578b78",
    "ibm-280_P100-1995": "20418d4541363a606c1540e90a392ee30cf8ecaa54b41815c85f3954d42b59bd",
    "ibm-284_P100-1995": "3273c3a1c0df35467787153f8bec20068ccc03d2b9523fe05b8b1bd21f463174",
    "ibm-285_P100-1995": "570c03577bad601823f2de56e6e4a514b4bb9e6fc1ed1e198e3dcdb8aa369d57",
    "ibm-297_P100-1995": "3d51e5bae55e469279e67aa1e1c8ce95b2757264b1fe89b5708b062835a1bd05",
    "ibm-424_P100-1995": "7001e69a614689d3632b0394bee5efde40ea51f94d1443bd3f6d202dbc9c1212",
    "ibm-500_P100-1995": "a14579869168fee8e85e0e61e695d4cc61cc5713d1c17cd0ba6a9386e0e72410",
    "ibm-870_P100-1995": "bb219feebd59060da8928b41ff64f3f6fa1c18cbcb3352d026a0d7163b35b243",
    "ibm-871_P100-1995": "b32a814947cbe28c0596281ea8fff0f0708e6e8cc28dc94476c5b898944a79c7",
    "ibm-875_P100-1995": "88047e8052d6535426c4c39401332532570115ac8e568fe88ea2690b8aec439e",
    "ibm-1025_P100-1995": "5d0baa307342441f970a6843826faced1c4aaf617c60e285f8a40bf8391a4917",
    "ibm-1026_P100-1995": "3057eb4f948586ef6a87348461672d607d4f714fc48cd9cf5e19d9da72a7efce",
    "ibm-1112_P100-1995": "c72593b83a6cb9c0790b7cdfaf36eb0e4587671dd9ff5a1fffe8d060576cc1b3",
    "ibm-1141_P100-1997": "4a2089feda91dfe5a6ed7996d2b99d8d7595ed73635384974d0400f836af5977",
    "ibm-1142_P100-1997": "6857e2c619f2e31867ec6d01edcd21952235fa5304a383a2512c7ba6070f43a4",
    "ibm-1143_P100-1997": "47eb77b5d1d1dfd44ff7d64240bef77f131c11189a6175f3a3e51976e6a15539",
    "ibm-1144_P100-1997": "b9f4e3a14ecc089bd4b5d9e7ce8dd74a893073f316e25a2908e149b2deb5e811",
    "ibm-1145_P100-1997": "e8dfea6227b13ba129f979d59b84cd2d044f734b8f7b0a449d8a07767b3e4d9d",
    "ibm-1146_P100-1997": "546b40fce3ba1e5c1f04e77c4d34c2fe23161c37659de795b3aa341dbe8f5406",
    "ibm-1147_P100-1997": "2a0ae33bfed0ec7769ec40a69745860a6a5d42ac9f16c1dc99db4025cd338f2e",
    "ibm-1148_P100-1997": "5c08f8f6d5c9b3a1822258aecc657def49fcfa12fa0f6454333dae81a32a07fb",
    "ibm-1149_P100-1997": "aedcb85719c66f8050713e0da96a8290b45de1068bb7e44e082fcf28a1c2bb88",
}
with open("internal/codepage/sbcs_tables.go", "w") as out:
    print("// Code generated from Unicode ICU mappings by docs/gen_sbcs.py. DO NOT EDIT.", file=out)
    print("// See docs/UNICODE-LICENSE.txt.\n\npackage codepage\n", file=out)
    for name, digest in sources.items():
        if len(sys.argv) > 1:
            data = pathlib.Path(sys.argv[1], name + ".ucm").read_bytes()
        else:
            data = urllib.request.urlopen(release + name + ".ucm", timeout=30).read()
        if hashlib.sha256(data).hexdigest() != digest:
            raise ValueError(name)
        chars = [0xFFFD] * 256
        for u, b in re.findall(r"^<U([0-9A-F]{4})> +\\x(..) \|0", data.decode(), re.M):
            chars[int(b, 16)] = int(u, 16)
        text = "".join("\\u%04x" % c for c in chars)
        print('const table%s = "%s"' % (name[4:name.index("_")], text), file=out)

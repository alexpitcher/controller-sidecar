#!/usr/bin/env python3
"""Extract every access-point entry from a UniFi Network uidb.json.

Usage: uidb-uap-extract.py /usr/lib/unifi/dl/uidb/uidb.json <network-application-version> > uidb-uap.json

Output shape matches uidb-extract.json: devices: {SKU (or "SKU (model)" where one SKU has two model codes): {minAdoptVersion, network, product, shortnames, sysid}}.
The whole `unifi.network` block is kept. Vendor catalogue facts only; nothing from any device.
"""
import hashlib, json, sys

path, version = sys.argv[1], sys.argv[2]
raw = open(path, "rb").read()
db = json.loads(raw)
devices = {}
for e in db["devices"]:
    net = (e.get("unifi") or {}).get("network") or {}
    if net.get("type") != "uap":
        continue
    key = e["sku"]
    if sum(1 for o in db["devices"] if o["sku"] == key and ((o.get("unifi") or {}).get("network") or {}).get("type") == "uap") > 1:
        key = "%s (%s)" % (e["sku"], net.get("model"))  # five SKUs have two hardware revisions with different model codes
    devices[key] = {
        "minAdoptVersion": e.get("minAdoptVersion"),
        "network": net,
        "product": (e.get("product") or {}).get("name"),
        "shortnames": e.get("shortnames"),
        "sysid": e.get("sysid"),
    }
json.dump({
    "_provenance": {
        "contains_real_device_data": False,
        "network_application_version": version,
        "note": "Vendor-published catalogue facts, not captured from any device. Every entry whose unifi.network.type is uap; the network block is complete.",
        "source": "usr/lib/unifi/dl/uidb/uidb.json as installed on the isolated work-lab controller",
        "uidb_json_sha256": hashlib.sha256(raw).hexdigest(),
        "uidb_version_field": db.get("version"),
        "script": "testdata/unifi/uidb-uap-extract.py",
    },
    "devices": dict(sorted(devices.items())),
}, sys.stdout, indent=1, sort_keys=True)
print()

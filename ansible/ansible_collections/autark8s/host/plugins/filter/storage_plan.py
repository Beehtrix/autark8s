#!/usr/bin/env python3
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

"""Plans the storage role's changes from a raw observation of a host and its declared storage block."""

import json
import os
import re
import shlex
import sys
import uuid as uuidlib
import xml.etree.ElementTree as ET

KEYS = {
    "lsblk": "lsblk --json --bytes --paths -o NAME,TYPE,SIZE,PKNAME,START,LOG-SEC,MOUNTPOINTS",
    "findmnt": "findmnt --json -o TARGET,SOURCE,FSTYPE",
    "fstab": "findmnt --fstab --json -o TARGET,SOURCE",
    "crypttab": "cat /etc/crypttab",
    "pvs": "pvs --reportformat json --units b --nosuffix -o "
    "pv_name,vg_name,pv_uuid,vg_uuid,dev_size,pv_size,pe_start,pv_pe_count,pv_pe_alloc_count",
    "pvs-all": "pvs --devicesfile '' --reportformat json --units b --nosuffix -o "
    "pv_name,vg_name,pv_uuid,vg_uuid,dev_size,pv_size,pe_start,pv_pe_count,pv_pe_alloc_count",
    "vgs": "vgs --devicesfile '' --reportformat json --units b --nosuffix -o vg_name,vg_uuid,vg_extent_size,pv_count",
    "lvs": "lvs -a --devicesfile '' --reportformat json --units b --nosuffix -o "
    "lv_name,vg_name,vg_uuid,lv_path,lv_dm_path,lv_attr,lv_size",
    "pvs-segments": "pvs --devicesfile '' --segments --reportformat json --units b --nosuffix -o "
    "pv_name,vg_uuid,pvseg_start,pvseg_size,lv_name",
    "mdadm-examine": "mdadm --examine --scan --verbose",
    "domains": "virsh list --all --name",
    "resolve:<id>": "readlink -e /dev/disk/by-id/<id>",
    "sfdisk:<id>": "sfdisk --json /dev/disk/by-id/<id>",
    "md-member:<id>": "mdadm --examine --export /dev/disk/by-id/<id>",
    "mdadm-detail:<md>": "mdadm --detail --export /dev/<md>",
    "md-degraded:<md>": "cat /sys/block/<md>/md/degraded",
    "luks-dump:<dev>": "cryptsetup luksDump /dev/<dev>",
    "crypt-status:<mapper>": "cryptsetup status <mapper>",
    "dumpxml:<vm>": "virsh dumpxml <vm>",
    "wipefs:<dev>": "wipefs --json --output TYPE,UUID <the device's lsblk path>",
    "vm-disk:<vm>:<target>": "lsblk --nodeps --noheadings --paths --output NAME <the block disk's source path>",
}
TABLE_SIGNS = {"gpt", "dos", "PMBR"}
KEPT_SIGNS = {"crypto_LUKS", "LVM2_member", "linux_raid_member"}
EFI_MEMBER_SIGNS = ["linux_raid_member", "vfat"]
OPEN_ON = {
    "cryp": ("a LUKS mapping", "crypto_LUKS"),
    "lvm": ("a logical volume", "LVM2_member"),
    "raid": ("an array", "linux_raid_member"),
}
STATIC_KEYS = [k for k in KEYS if ":" not in k]
DRIVE_KEYS = ["resolve", "sfdisk", "md-member"]

BIOS_BOOT = "21686148-6449-6E6F-744E-656564454649"
ESP = "C12A7328-F81F-11D2-BA4B-00A0C93EC93B"
TYPE_LUKS = "CA7D7CCB-63ED-4C53-861C-1742536059CC"
TYPE_LVM = "E6D6D379-F507-44C2-A23C-238F2A3DF928"
TYPE_RAID = "A19D880F-05FC-4D3B-A006-743F0F84911E"
TYPECODE = {TYPE_LUKS: "8309", TYPE_LVM: "8e00"}
CRYPTTAB_BEGIN = "# BEGIN storage role"
CRYPTTAB_END = "# END storage role"
MIB = 1 << 20
GIB = 1 << 30
LAYOUT_SLACK = 64 * MIB
ALIGN = 2048
SAME_SIZE_SECTORS = 2048
PARTUUID_NS = uuidlib.UUID("1b671a64-40d5-491e-99b0-da01ff1f3341")
REINSTALL = "Changing it is a reinstall."
REPLACE = "docs/procedures/replace-a-mirrored-drive.md"
REMOVE_ORDER = [
    "add_to_devices_file",
    "retire_pool",
    "remove_vg",
    "close_luks",
    "erase_luks",
    "stop_array",
    "delete_partition",
    "wipe_drive",
]
RESIZE_ORDER = ["resume_pvmove", "pvmove", "resize_pv", "resize_luks", "resize_partition"]
CREATE_ORDER = ["create_partition", "create_array", "format_luks", "open_luks", "create_vg"]


def gib(n):
    return f"{n / GIB:.2f} GiB"


def _int(v):
    return int(float(v)) if v not in (None, "") else 0


def reads_signatures(kind):
    """Returns whether wipefs is asked what a device of this lsblk type holds: a drive, partition, array or LUKS mapping."""
    return kind in ("disk", "part", "crypt") or (kind or "").startswith("raid")


def wipefs_signatures(text):
    """Returns the signatures wipefs --json printed, as [(type, uuid)], or None when the text isn't its output."""
    try:
        return [(r["type"], r.get("uuid")) for r in json.loads(text)["signatures"]]
    except (ValueError, KeyError, TypeError):
        return None


class Observation:
    """The host as observed: block devices, tables, mounts, LVM, md, LUKS and VMs, parsed from raw output."""

    def __init__(self, observed, declared):
        self.errors = []
        self.cmds = (observed or {}).get("commands", {})
        self.declared = declared
        self.check_mode = bool(declared.get("check_mode"))
        storage = declared.get("storage") or {}
        on = (storage.get("system") or {}).get("on")
        # The drives of a mirrored system: one of them may be gone, which the planner holds rather than refuses.
        self.sys_ids = set(((storage.get("arrays") or {}).get(on) or {}).get("drives") or [])
        missing = [k for k in STATIC_KEYS if k not in self.cmds]
        missing += [
            k + ":" + d for d in declared.get("hardware_drives", []) for k in DRIVE_KEYS if k + ":" + d not in self.cmds
        ]
        for k in missing:
            self.errors.append(
                f"the observation has no {k} ({KEYS.get(k.split(':')[0] + (':<id>' if ':' in k else ''), '')})"
            )
        if missing:
            return
        self._block()
        self._contents()
        self._mounts()
        self._lvm()
        self._md()
        self._signatures()
        self._luks()
        self._domains()

    def out(self, key, empty_rcs=(127,)):
        c = self.cmds.get(key)
        if c is None:
            return None
        if c.get("rc", 0) in empty_rcs:
            return ""
        if c.get("rc", 0) != 0:
            self.errors.append(f"{key} failed with exit code {c.get('rc')}")
            return ""
        return c.get("stdout", "")

    def need(self, key):
        """Returns a command's output, refusing a non-zero exit or empty output."""
        c = self.cmds[key]
        if c.get("rc", 0) != 0:
            self.errors.append(f"{key} failed with exit code {c.get('rc')}")
            return ""
        if not (c.get("stdout") or "").strip():
            self.errors.append(f"{key} printed nothing")
            return ""
        return c["stdout"]

    def parsed(self, key, text, parse, what):
        """Returns parse(text), refusing output that isn't what the command prints."""
        try:
            return parse(text)
        except (ValueError, KeyError, TypeError, AttributeError):
            self.errors.append(f"{key} isn't {what} output")
            return None

    def _block(self):
        self.devs = {}
        self.parents = {}
        self.children = {}

        def walk(node, parent):
            name = node["name"]
            d = self.devs.setdefault(name, {k: v for k, v in node.items() if k != "children"})
            d["mounts"] = [m for m in (node.get("mountpoints") or []) if m]
            self.parents.setdefault(name, [])
            self.children.setdefault(name, [])
            if parent and parent not in self.parents[name]:
                self.parents[name].append(parent)
                self.children[parent].append(name)
            for c in node.get("children") or []:
                walk(c, name)

        text = self.need("lsblk")
        nodes = (
            self.parsed("lsblk", text, lambda t: json.loads(t).get("blockdevices", []), "lsblk --json") if text else []
        )
        for n in nodes or []:
            walk(n, None)
        self.drives = {}
        for did in self.declared.get("hardware_drives", []):
            r = self.cmds["resolve:" + did]
            dev = r.get("stdout", "").strip() if r.get("rc", 0) == 0 else ""
            info = {"id": did, "dev": dev or None, "table": None}
            if not dev:
                if did not in self.sys_ids:
                    self.errors.append(f"the drive {did} isn't on the host (/dev/disk/by-id/{did} doesn't resolve)")
            elif dev not in self.devs:
                self.errors.append(f"{did} resolves to {dev}, which lsblk doesn't list")
            elif self.devs[dev]["type"] != "disk":
                self.errors.append(f"{did} resolves to {dev}, which is a {self.devs[dev]['type']}, not a whole drive")
            else:
                s = self.cmds["sfdisk:" + did]
                if s.get("rc", 0) == 0 and s.get("stdout", "").strip():
                    info["table"] = self.parsed(
                        "sfdisk:" + did,
                        s["stdout"],
                        lambda t: self._table(json.loads(t)["partitiontable"]),
                        "sfdisk --json",
                    )
            self.drives[did] = info
        self.drive_of = {i["dev"]: d for d, i in self.drives.items() if i["dev"]}
        ids = {}
        for did, info in self.drives.items():
            if info["dev"]:
                ids.setdefault(info["dev"], []).append(did)
        for dev, same in sorted(ids.items()):
            if len(same) > 1:
                self.errors.append(
                    f"{' and '.join(same)} in hardware.drives are the same drive {dev}: list each drive once"
                )

    def _contents(self):
        """Sets what each device holds and its UUID from wipefs, and a partition's number and UUID from its drive's table."""
        self.signs = {}
        for name, d in self.devs.items():
            d["fstype"] = d["uuid"] = d["partn"] = d["partuuid"] = None
            if d["type"] == "part":
                m = re.search(r"(\d+)$", name)
                d["partn"] = int(m.group(1)) if m else None
                tables = [self.drives[self.drive_of[x]]["table"] for x in self.parents[name] if x in self.drive_of]
                entry = [e for t in tables if t for e in t["parts"] if e["n"] == d["partn"]]
                if len(entry) == 1:
                    d["partuuid"] = entry[0]["uuid"]
            c = self.cmds.get("wipefs:" + os.path.basename(name))
            if c is None or c.get("rc", 0) != 0 or not reads_signatures(d["type"]):
                continue
            signs = self.signs[name] = wipefs_signatures(c.get("stdout"))
            fs = sorted({t for t, _ in signs or []} - TABLE_SIGNS)
            if len(fs) > 1:
                d["several"] = fs
            if len(fs) == 1 or fs == EFI_MEMBER_SIGNS:
                keep = fs[0]
                d["fstype"] = keep
                d["uuid"] = [u for t, u in signs if t == keep][0]

    def _signatures(self):
        """Refuses a device on a hardware drive whose wipefs reading fails, is unclear or disagrees with sfdisk or the kernel.

        A member of the array mounted at /boot/efi carries two: the install gives that array metadata 1.0, at the
        member's end, so its start reads as the vfat filesystem the array holds."""
        efi = {m["uuid"] for n, m in self.md.items() if "/boot/efi" in self.devs[n]["mounts"]}
        efi_members = {x for e in self.arrays if e["uuid"] in efi for x in e["devices"]}
        for name, d in sorted(self.devs.items()):
            if not self.signed(name):
                continue
            key = "wipefs:" + os.path.basename(name)
            if key not in self.cmds:
                self.errors.append(f"the observation has no {key}")
                continue
            self.out(key, empty_rcs=())
            if self.cmds[key].get("rc", 0) != 0:
                continue
            if self.signs[name] is None:
                self.errors.append(f"{key} isn't wipefs --json output")
                continue
            found = {t for t, _ in self.signs[name]}
            fs = d.get("several")
            if fs == EFI_MEMBER_SIGNS and name in efi_members:
                pass
            elif fs and set(fs) & KEPT_SIGNS:
                d["fstype"] = d["uuid"] = None
                self.errors.append(
                    f"{name} carries several signatures ({', '.join(fs)}), one of a kind the role keeps: check it by hand; "
                    f"`wipefs --all {name}` clears it if nothing on it is needed"
                )
            elif fs:
                d["mixed"] = fs
            for kind, want in sorted({OPEN_ON.get(self.devs[c]["type"][:4]) for c in self.children[name]} - {None}):
                if d.get("fstype") != want and not (fs and set(fs) & KEPT_SIGNS):
                    self.errors.append(
                        f"the kernel has {kind} on {name}, and wipefs finds {', '.join(fs or []) or d.get('fstype') or 'nothing'} on it"
                    )
            if d["type"] == "disk":
                table = self.drives[self.drive_of[name]]["table"]
                signs = sorted(found & TABLE_SIGNS, key=str.lower)
                if not table and signs:
                    self.errors.append(
                        f"wipefs finds a partition table ({', '.join(signs)}) on {name}, and sfdisk reads none"
                    )
                elif table and table["label"] not in found:
                    self.errors.append(
                        f"sfdisk reads a {table['label']} partition table on {name}, and wipefs finds {', '.join(signs) or 'none'}"
                    )

    def _table(self, pt):
        t = {
            "label": pt.get("label"),
            "sector": _int(pt.get("sectorsize", 512)),
            "first": _int(pt.get("firstlba", 2048)),
            "last": _int(pt.get("lastlba", 0)),
            "parts": [],
        }
        for p in pt.get("partitions", []):
            m = re.search(r"(\d+)$", p.get("node", ""))
            t["parts"].append(
                {
                    "n": int(m.group(1)) if m else 0,
                    "start": _int(p["start"]),
                    "size": _int(p["size"]),
                    "type": (p.get("type") or "").upper(),
                    "uuid": (p.get("uuid") or "").lower(),
                    "name": p.get("name", ""),
                }
            )
        return t

    def _mounts(self):
        def flat(nodes):
            for n in nodes:
                yield n
                yield from flat(n.get("children") or [])

        def rows(key, text, what):
            found = self.parsed(key, text, lambda t: json.loads(t).get("filesystems", []), what) if text else []
            return list(flat(found or []))

        self.mounts = [
            {"target": m["target"], "source": re.sub(r"\[.*\]$", "", m.get("source") or ""), "fstype": m.get("fstype")}
            for m in rows("findmnt", self.need("findmnt"), "findmnt --json")
        ]
        for m in self.mounts:
            if m["source"] in self.devs and m["target"] not in self.devs[m["source"]]["mounts"]:
                self.errors.append(f"findmnt shows {m['source']} mounted at {m['target']}, and lsblk doesn't")
        self.fstab = rows("fstab", self.out("fstab", empty_rcs=(1, 127)), "findmnt --fstab --json")
        self.crypttab = self.out("crypttab", empty_rcs=(1, 127)) or ""

    def report(self, key):
        text = self.need(key)
        if not text:
            return []
        try:
            rep = json.loads(text)["report"]
            rows = list(rep[0].values())[0]
        except (ValueError, KeyError, IndexError, TypeError, AttributeError):
            rows = None
        if not isinstance(rows, list) or len(rep) != 1:
            self.errors.append(f"{key} isn't an LVM report")
            return []
        return rows

    def _lvm(self):
        self.pvs_listed = {self.canon(p["pv_name"]) for p in self.report("pvs")}
        self.pvs = {self.canon(p["pv_name"]): dict(p, pv_name=self.canon(p["pv_name"])) for p in self.report("pvs-all")}
        self.vgs = {v["vg_uuid"]: v for v in self.report("vgs")}
        self.lvs = self.report("lvs")
        self.segments = [dict(x, pv_name=self.canon(x.get("pv_name"))) for x in self.report("pvs-segments")]
        self.vg_pvs = {}
        for name, p in self.pvs.items():
            if p.get("vg_uuid"):
                self.vg_pvs.setdefault(p["vg_uuid"], []).append(name)
        names = {}
        for v in self.vgs.values():
            names.setdefault(v["vg_name"], []).append(v["vg_uuid"])
        for name, uuids in sorted(names.items()):
            if len(uuids) > 1:
                self.errors.append(
                    f"two volume groups are named {name} ({', '.join(sorted(uuids))}): rename one by hand"
                )
        for name, p in sorted(self.pvs.items()):
            if p.get("vg_uuid") and p["vg_uuid"] not in self.vgs:
                self.errors.append(
                    f"pvs shows {name} in the volume group {p.get('vg_name')} ({p['vg_uuid']}), which vgs doesn't list"
                )
        for lv in self.lvs:
            if lv.get("vg_uuid") not in self.vgs:
                self.errors.append(
                    f"lvs shows {lv.get('lv_name')} in the volume group {lv.get('vg_name')} ({lv.get('vg_uuid')}), which vgs doesn't list"
                )
        for u, v in sorted(self.vgs.items()):
            if _int(v.get("pv_count")) != len(self.vg_pvs.get(u, [])):
                self.errors.append(
                    f"vgs counts {v.get('pv_count')} physical volumes in {v['vg_name']}, and pvs shows {len(self.vg_pvs.get(u, []))}"
                )
        for name, p in sorted(self.pvs.items()):
            if not p.get("vg_uuid"):
                continue
            segs = [x for x in self.segments if x.get("pv_name") == name]
            alloc = sum(_int(x.get("pvseg_size")) for x in segs if x.get("lv_name"))
            total = sum(_int(x.get("pvseg_size")) for x in segs)
            if alloc != _int(p.get("pv_pe_alloc_count")):
                self.errors.append(
                    f"pvs-segments accounts for {alloc} of the {_int(p.get('pv_pe_alloc_count'))} allocated extents of {name}"
                )
            elif total != _int(p.get("pv_pe_count")):
                self.errors.append(f"pvs-segments covers {total} of the {_int(p.get('pv_pe_count'))} extents of {name}")
        for lv in self.lvs:
            if len(lv.get("lv_attr") or "") < 6:
                self.errors.append(
                    f"can't read the attributes of the logical volume {lv.get('lv_path') or lv.get('lv_name')} ({lv.get('lv_attr') or 'none'})"
                )
        hw = {i["dev"] for i in self.drives.values() if i["dev"]}
        for name, d in sorted(self.devs.items()):
            disks = self.disks_under(name)
            if d["type"] == "lvm" or not disks or not set(disks) <= hw:
                continue
            p = self.pvs.get(name)
            if d.get("several"):
                continue
            if p and d.get("fstype") != "LVM2_member":
                self.errors.append(
                    f"LVM reports {name} as a physical volume{' of ' + p['vg_name'] if p.get('vg_name') else ''}, and wipefs finds {d.get('fstype') or 'no LVM signature'} on it: check it by hand"
                )
            elif not p and d.get("fstype") == "LVM2_member":
                self.errors.append(f"wipefs finds an LVM signature on {name} that LVM doesn't report: check it by hand")
        for name in sorted(set(self.pvs) - set(self.devs)):
            self.errors.append(f"LVM reports {name} as a physical volume, which lsblk doesn't list")

    def canon(self, name):
        """Returns lsblk's name for a device named by kernel name, by-id, by-partuuid, by-uuid or /dev/md/<name>."""
        if name in self.devs:
            return name
        m = re.match(r"/dev/disk/by-(id|partuuid|uuid)/(.+)$|/dev/md/(.+)$", name or "")
        if not m:
            return name
        if m.group(1) == "id" and m.group(2).startswith("md-uuid-") and hasattr(self, "md"):
            found = [n for n, a in self.md.items() if a["uuid"].lower() == m.group(2)[len("md-uuid-") :].lower()]
            return found[0] if len(found) == 1 else name
        if m.group(1) == "id":
            did, part = re.match(r"(.+?)(?:-part(\d+))?$", m.group(2)).groups()
            r = self.cmds.get("resolve:" + did)
            dev = (r.get("stdout") or "").strip() if r and r.get("rc", 0) == 0 else ""
            if dev and part:
                dev = [c for c in self.children.get(dev, []) if self.devs[c].get("partn") == int(part)]
                return dev[0] if len(dev) == 1 else name
            return dev or name
        if m.group(1):
            key = "partuuid" if m.group(1) == "partuuid" else "uuid"
            found = [n for n, d in self.devs.items() if (d.get(key) or "").lower() == m.group(2).lower()]
        else:
            found = [
                n
                for n in self.devs
                if re.search(
                    rf"(?m)^MD_DEVNAME={re.escape(m.group(3))}$",
                    (self.cmds.get("mdadm-detail:" + os.path.basename(n)) or {}).get("stdout") or "",
                )
            ]
        return found[0] if len(found) == 1 else name

    def _md(self):
        signs = [
            n
            for n, d in sorted(self.devs.items())
            if d["type"].startswith("raid") or d.get("fstype") == "linux_raid_member"
        ]
        c = self.cmds["mdadm-examine"]
        rc = c.get("rc", 0)
        text = c.get("stdout") or "" if rc != 127 else ""
        if rc == 127 and signs:
            n = signs[0]
            what = "is an md array" if self.devs[n]["type"].startswith("raid") else "has an md signature"
            self.errors.append(f"mdadm isn't installed, and {n} {what}")
        self.arrays = []
        cur = None
        for line in text.splitlines():
            if line.startswith("ARRAY"):
                f = dict(x.split("=", 1) for x in line.split()[2:] if "=" in x)
                cur = {
                    "uuid": f.get("UUID", ""),
                    "name": f.get("name") or line.split()[1].rsplit("/", 1)[-1],
                    "devices": [],
                }
                cur["suffix"] = cur["name"].split(":")[-1]
                self.arrays.append(cur)
            elif cur and "devices=" in line:
                cur["devices"] = [self.canon(d) for d in line.split("devices=", 1)[1].strip().split(",") if d]
        self.md = {}
        for name, d in self.devs.items():
            if d["type"].startswith("raid"):
                base = os.path.basename(name)
                text = self.out("mdadm-detail:" + base) if "mdadm-detail:" + base in self.cmds else None
                if text is None:
                    self.errors.append(f"the observation has no mdadm-detail:{base}")
                    continue
                f = dict(l.split("=", 1) for l in text.splitlines() if "=" in l)
                deg = self.out("md-degraded:" + base) if "md-degraded:" + base in self.cmds else None
                if not f.get("MD_UUID") or deg is None or not deg.strip().isdigit():
                    self.errors.append(f"can't read mdadm --detail or the degraded count of {name}")
                    continue
                self.md[name] = {
                    "uuid": f["MD_UUID"],
                    "name": f.get("MD_NAME", ""),
                    "level": f.get("MD_LEVEL", ""),
                    "members": [
                        self.canon(v) for k, v in f.items() if k.startswith("MD_DEVICE_") and k.endswith("_DEV")
                    ],
                    "degraded": int(deg.strip()),
                }
        self.member_sb = {}
        for did, info in self.drives.items():
            if not info["dev"]:
                continue
            c = self.cmds["md-member:" + did]
            f = dict(l.split("=", 1) for l in (c.get("stdout") or "").splitlines() if "=" in l)
            if f.get("MD_UUID"):
                if c.get("rc", 0) != 0:
                    self.errors.append(f"mdadm --examine of {did} printed a superblock and exited {c.get('rc')}")
                name = f.get("MD_NAME", "")
                self.member_sb[info["dev"]] = {"uuid": f["MD_UUID"], "name": name, "suffix": name.split(":")[-1]}
            else:
                self.member_sb[info["dev"]] = None
            dev = info["dev"]
            signed = self.devs.get(dev, {}).get("fstype") == "linux_raid_member"
            sb = self.member_sb.get(dev)
            if c.get("rc", 0) == 127 or self.devs.get(dev, {}).get("several"):
                continue
            if signed and not sb:
                self.errors.append(
                    f"wipefs finds an md signature on {dev}, and mdadm --examine of {did} shows no superblock"
                )
            elif sb and not signed:
                self.errors.append(
                    f"mdadm --examine of {did} shows the superblock of {sb['name']}, and wipefs finds no md signature on {dev}"
                )
        hw = {i["dev"] for i in self.drives.values() if i["dev"]}
        for n in signs:
            on_hw = any(a in hw for a in [n] + self.ancestors(n))
            if not on_hw or self.devs[n]["type"].startswith("raid"):
                continue
            if not any(n in e["devices"] for e in self.arrays):
                sb = self.member_sb.get(n)
                self.errors.append(
                    f"the md superblock on {n}{f' (array {sb["name"]})' if sb else ''} isn't in mdadm --examine --scan"
                )
        for n, m in sorted(self.md.items()):
            e = [e for e in self.arrays if e["uuid"] == m["uuid"]]
            if not e:
                self.errors.append(f"{n} ({m['uuid']}) isn't in mdadm --examine --scan")
            elif set(e[0]["devices"]) != set(m["members"]) and not self._removed_members(m, e[0]):
                self.errors.append(
                    f"mdadm --detail of {n} names {', '.join(sorted(m['members']))}, and mdadm --examine --scan names {', '.join(sorted(e[0]['devices']))}"
                )

    def _removed_members(self, m, e):
        """Says whether the disagreement is a member removed from an array on a mirrored system's drives, which keeps its
        superblock: the array is degraded, mdadm --examine --scan names every member mdadm --detail names and more, and
        every device it names is a partition of a drive of the system array. A host with one system drive has no such
        drives, so there, and for any other array, the disagreement stays refused."""
        sys_devs = {self.drives[d]["dev"] for d in self.sys_ids if self.drives.get(d, {}).get("dev")}
        return (
            bool(m["degraded"])
            and set(m["members"]) < set(e["devices"])
            and all(
                x in self.devs and self.devs[x]["type"] == "part" and set(self.disks_under(x)) <= sys_devs
                for x in e["devices"]
            )
        )

    def _luks(self):
        self.luks = {}
        self.crypt = {}
        for name, d in self.devs.items():
            base = os.path.basename(name)
            if d.get("fstype") == "crypto_LUKS":
                text = self.out("luks-dump:" + base) if "luks-dump:" + base in self.cmds else None
                if text is None:
                    self.errors.append(f"the observation has no luks-dump:{base}")
                    continue
                f = {}
                for l in text.splitlines():
                    m = re.match(r"\s*(UUID|Label|offset|sector):\s*(\S+)", l)
                    if m and m.group(1) not in f:
                        f[m.group(1)] = m.group(2)
                if (f.get("UUID") or "").lower() != (d.get("uuid") or "").lower():
                    self.errors.append(
                        f"can't read the LUKS header on {name}: luksDump shows UUID {f.get('UUID', 'none')}, wipefs {d.get('uuid')}"
                    )
                    continue
                label = f.get("Label")
                self.luks[name] = {
                    "uuid": f.get("UUID", d.get("uuid")),
                    "label": None if label == "(no" else label,
                    "offset": _int(f.get("offset", 0)),
                    "sector": _int(f.get("sector", 512)),
                }
            if d["type"] == "crypt":
                text = self.out("crypt-status:" + base) if "crypt-status:" + base in self.cmds else None
                if text is None:
                    self.errors.append(f"the observation has no crypt-status:{base}")
                    continue
                f = {}
                for l in text.splitlines():
                    m = re.match(r"\s*(device|offset|size|sector size):\s*(\S+)", l)
                    if m:
                        f[m.group(1)] = m.group(2)
                if not f.get("device") or not _int(f.get("size")):
                    self.errors.append(f"can't read the status of the LUKS mapping {name}")
                    continue
                if self.canon(f["device"]) not in self.parents.get(name, []):
                    self.errors.append(
                        f"cryptsetup status of {name} names {f['device']}, and lsblk shows it on {', '.join(self.parents.get(name, [])) or 'nothing'}"
                    )
                    continue
                self.crypt[name] = {
                    "device": f.get("device"),
                    "offset": _int(f.get("offset")) * 512,
                    "size": _int(f.get("size")) * 512,
                    "sector": _int(f.get("sector size", 512)),
                }

    def _domains(self):
        c = self.cmds["domains"]
        self.libvirt = c.get("rc", 0) == 0
        if c.get("rc", 0) not in (0, 127):
            self.errors.append(
                f"virsh list failed with exit code {c.get('rc')}: libvirt is installed and didn't answer"
            )
        text = c.get("stdout", "") if self.libvirt else ""
        self.domains = {}
        for vm in [l.strip() for l in text.splitlines() if l.strip()]:
            disks = []
            if "dumpxml:" + vm not in self.cmds:
                self.errors.append(f"the observation has no dumpxml:{vm}")
                continue
            found = vm_disks(self.need("dumpxml:" + vm))
            if found is None:
                self.errors.append(f"dumpxml:{vm} isn't virsh dumpxml output")
            for kind, target, src in found or []:
                if kind == "volume":
                    disks.append(src)
                    continue
                key = f"vm-disk:{vm}:{target}"
                if key not in self.cmds:
                    self.errors.append(f"the observation has no {key}")
                    continue
                name = self.out(key, empty_rcs=(32,)).strip()
                if name:
                    disks.append(name)
            self.domains[vm] = disks

    # Tree helpers.
    def ancestors(self, name):
        seen, todo = [], list(self.parents.get(name, []))
        while todo:
            p = todo.pop(0)
            if p not in seen:
                seen.append(p)
                todo += self.parents.get(p, [])
        return seen

    def descendants(self, name):
        seen, todo = [], list(self.children.get(name, []))
        while todo:
            c = todo.pop(0)
            if c not in seen:
                seen.append(c)
                todo += self.children.get(c, [])
        return seen

    def disks_under(self, name):
        return [a for a in [name] + self.ancestors(name) if self.devs.get(a, {}).get("type") == "disk"]

    def signed(self, name):
        """Returns whether a device is a drive, partition, array or LUKS mapping wholly on the host file's drives."""
        hw = {i["dev"] for i in self.drives.values() if i["dev"]}
        disks = self.disks_under(name)
        return bool(disks) and set(disks) <= hw and reads_signatures(self.devs[name]["type"])

    def by_tag(self, source):
        m = re.match(r"(UUID|PARTUUID)=(.+)", source or "")
        if not m:
            return source if source in self.devs else None
        key = "uuid" if m.group(1) == "UUID" else "partuuid"
        found = [n for n, d in self.devs.items() if (d.get(key) or "").lower() == m.group(2).lower()]
        return found[0] if len(found) == 1 else None


class Planner:
    """Turns an Observation and the declared storage into refusals, notes and an ordered action list."""

    def __init__(self, obs, declared):
        self.o = obs
        self.d = declared
        self.storage = declared.get("storage") or {}
        self.system = self.storage.get("system") or {}
        self.vgs = self.storage.get("volume_groups") or {}
        self.arrays = self.storage.get("arrays") or {}
        # A mirrored host's system is on an array; its system drives are that array's, else the one system drive.
        self.mirrored = self.system.get("on") in self.arrays
        self.sys_ids = (
            list(self.arrays[self.system["on"]].get("drives") or []) if self.mirrored else [self.system.get("on")]
        )
        self.sys_arrays = set()
        self.sys_hold = []
        self.held_asks = []
        self.errors = list(obs.errors)
        self.notes = []
        self.actions = []

    def plan(self):
        if not self.errors:
            self._declaration()
            self._protect()
        for step in (
            self._kernel_vs_disk,
            self._walk_all,
            self._removals,
            self._layout,
            self._resizes,
            self._creates,
            self._held_changes,
        ):
            if not self.errors:
                step()
        if not self.errors:
            self.guard(self.actions)
        if self.errors:
            return {"errors": self.errors, "actions": [], "notes": self.notes}
        return {
            "errors": [],
            "actions": self._ordered(),
            "notes": self.notes,
            "protected": sorted(self.protected),
            "root_vg_uuid": self.root_vg_uuid,
        }

    def guard(self, actions):
        """Refuses any action that touches the protected set or re-creates a system drive's table."""
        o = self.o
        uuids = {(o.devs[n].get("partuuid") or "").lower() for n in self.protected} - {""}
        uuids |= {p["uuid"] for t in self.sys_tables.values() for p in t["parts"] if p["type"] in (BIOS_BOOT, ESP)}
        numbers = {did: {p["n"] for p in t["parts"] if p["uuid"] in uuids} for did, t in self.sys_tables.items()}
        uuids |= {o.md[n]["uuid"].lower() for n in self.protected if n in o.md}
        root_vg = {self.root_vg_uuid, o.vgs.get(self.root_vg_uuid, {}).get("vg_name")} - {None}
        by_partuuid = {(d.get("partuuid") or "").lower(): n for n, d in o.devs.items() if d.get("partuuid")}

        def strings(v):
            if isinstance(v, str):
                yield v
            elif isinstance(v, dict):
                for x in v.values():
                    yield from strings(x)
            elif isinstance(v, list):
                for x in v:
                    yield from strings(x)

        for a in actions:
            what = f"{a.get('action')} {a.get('target')}"
            rest = {k: v for k, v in a.items() if k not in ("drive", "drive_dev")}
            if a.get("mapper"):
                rest["_mapper"] = "/dev/mapper/" + a["mapper"]
            for x in sorted(set(strings(rest))):
                m = re.match(r"/dev/disk/by-partuuid/(.+)$", x)
                dev = by_partuuid.get(m.group(1).lower()) if m else o.drives.get(x, {}).get("dev") or o.canon(x)
                if x.lower() in uuids or x in root_vg:
                    self.errors.append(f"{what} names {x}, which is protected; nothing was planned")
                elif dev in o.devs and ({dev} | set(o.descendants(dev))) & self.protected:
                    self.errors.append(f"{what} reaches {x}, which is protected; nothing was planned")
            if a.get("drive") in numbers and (a.get("new_table") or a.get("action") == "wipe_drive"):
                self.errors.append(f"{what} would re-create the system drive's table; nothing was planned")
            if a.get("number") in numbers.get(a.get("drive"), ()):
                self.errors.append(
                    f"{what} names partition {a['number']} of the system drive, which is protected; nothing was planned"
                )

    def _declaration(self):
        hw = set(self.d.get("hardware_drives", []))
        for v in sorted(set(self.vgs) & {"system", "images"}):
            self.errors.append(
                f"the volume group {v} is reserved: system is the root's volume group, images is the dir pool"
            )
        encrypted = [v for v, s in sorted(self.vgs.items()) if s.get("encrypted")]
        for v in encrypted:
            if not self.system.get("encrypted"):
                self.errors.append(
                    f"the volume group {v} is encrypted, and the system isn't: an encrypted volume group "
                    "needs an encrypted root, where its keyfile lives"
                )
        if encrypted and not self.d.get("has_passphrase"):
            self.errors.append(f"luks_passphrase isn't set, and the volume groups {', '.join(encrypted)} are encrypted")
        used = {}
        for a, spec in sorted(self.arrays.items()):
            for m in spec.get("drives", []):
                used.setdefault(m, []).append("the array " + a)
        for v, spec in sorted(self.vgs.items()):
            on = spec.get("on")
            if self.mirrored and on == self.system.get("on"):
                # Its mirror is named after it, as a declared array is: both would be /dev/md/<name> in mdadm.conf.
                if v in self.arrays:
                    self.errors.append(
                        f"the volume group {v} on the system array has the name of the array {v}: its mirror "
                        f"is /dev/md/{v} too"
                    )
                continue
            if self.mirrored and on in self.sys_ids:
                self.errors.append(
                    f"the volume group {v} is on {on}, a drive of the system array {self.system.get('on')}: put it on the array"
                )
                continue
            if on in self.arrays:
                if spec.get("size_gib"):
                    self.errors.append(f"the volume group {v} takes a slice of the array {on}: an array is used whole")
                used.setdefault("array:" + on, []).append("the volume group " + v)
                continue
            if on not in hw:
                self.errors.append(
                    f"the volume group {v} is on {on}, which is neither an array nor a drive in hardware.drives"
                )
            if not spec.get("size_gib") and on != self.system.get("on"):
                used.setdefault(on, []).append("the volume group " + v)
            else:
                used.setdefault("sliced:" + on, []).append(v)
        for m, users in sorted(used.items()):
            if m.startswith("sliced:"):
                continue
            if m in used and ("sliced:" + m) in used:
                users = users + ["the slices " + ", ".join(used["sliced:" + m])]
            if len(users) > 1:
                self.errors.append(f"{m.replace('array:', 'the array ')} is used by {' and '.join(users)}")
        for a in sorted(set(self.arrays) - {s.get("on") for s in self.vgs.values()} - {self.system.get("on")}):
            self.errors.append(
                f"the array {a} carries no volume group, so nothing can use it: put a volume group on it, "
                "or remove it from storage.arrays"
            )
        for m in sorted({m for a in self.arrays.values() for m in a.get("drives", [])}):
            if m not in hw:
                self.errors.append(f"the array member {m} isn't in hardware.drives")
        sd = self.system.get("on")
        unsized = [v for v, s in sorted(self.vgs.items()) if s.get("on") == sd and not s.get("size_gib")]
        if len(unsized) > 1 and self.mirrored:
            self.errors.append(
                f"the system array carries the volume groups {' and '.join(unsized)} without a size_gib: at most one can take "
                "the rest of its drives"
            )
        elif len(unsized) > 1:
            self.errors.append(
                f"the system drive carries the volume groups {' and '.join(unsized)} without a size_gib: at most one can take "
                "the rest of the drive"
            )

    def _protect(self):
        o = self.o
        root = [m for m in o.mounts if m["target"] == "/"]
        if not root or root[0]["source"] not in o.devs:
            self.errors.append("the root's device (findmnt /) isn't in lsblk")
            return
        self.root_dev = root[0]["source"]
        chain = [self.root_dev] + o.ancestors(self.root_dev)
        types = {n: o.devs[n]["type"] for n in chain}
        raid = [n for n in chain if types[n].startswith("raid")]
        if self.mirrored:
            self._protect_mirror(root[0], chain, types, raid)
            return
        if raid:
            self.errors.append(
                f"the root is on an md array ({raid[0]}), and storage.system.on {self.system.get('on')} names a drive, not an array. {REINSTALL}"
            )
            return
        disks = [n for n in chain if types[n] == "disk"]
        if len(disks) != 1:
            self.errors.append(
                f"the root sits on {len(disks)} disks ({', '.join(disks)}); one is expected. {REINSTALL}"
            )
            return
        self.root_disk = disks[0]
        sd = self.system.get("on")
        sd_dev = o.drives.get(sd, {}).get("dev")
        if sd not in o.drives:
            self.errors.append(f"storage.system.on {sd} isn't in hardware.drives")
            return
        if sd_dev != self.root_disk:
            self.errors.append(
                f"the disk under / is {self.root_disk} ({o.drive_of.get(self.root_disk, 'not in hardware.drives')}), not storage.system.on {sd}. {REINSTALL}"
            )
            return
        lvm = [n for n in chain if types[n] == "lvm"]
        crypt = [n for n in chain if types[n] == "crypt"]
        parts = [n for n in chain if types[n] == "part"]
        if not lvm or len(parts) != 1:
            self.errors.append(f"the root isn't a logical volume on one partition of {self.root_disk}. {REINSTALL}")
            return
        self.root_part = parts[0]
        self.root_pv = o.parents[lvm[0]][0]
        pv = o.pvs.get(self.root_pv)
        if not pv:
            self.errors.append(f"the root's physical volume {self.root_pv} isn't in pvs")
            return
        self.root_vg_uuid = pv["vg_uuid"]
        self.root_luks = self.root_part if crypt else None
        self._root_fs(root[0], crypt)
        table = o.drives[sd]["table"]
        if not table or table["label"] != "gpt":
            self.errors.append(
                f"{self.root_disk} ({sd}) has {f'a {table["label"]} partition table' if table else 'no partition table'}, not GPT. {REINSTALL}"
            )
            return
        self.sys_tables = {sd: table}
        self.sys_present = [sd]
        self.sys_devs = [self.root_disk]
        self.boot_dev = self._boot()
        if not self.boot_dev:
            return
        by_n = {p["n"]: p for p in table["parts"]}
        if not any(p["type"] in (BIOS_BOOT, ESP) for p in table["parts"]):
            self.errors.append(f"{self.root_disk} ({sd}) has no BIOS boot or EFI partition. {REINSTALL}")
        for dev, key, what in (
            (self.boot_dev, "boot_gib", "/boot (%s)"),
            (self.root_part, "root_gib", "the root's partition (%s)"),
        ):
            if o.disks_under(dev) != [self.root_disk] or o.devs[dev]["type"] != "part":
                self.errors.append((what % dev) + " isn't a partition of the system drive. " + REINSTALL)
                continue
            size = by_n[o.devs[dev]["partn"]]["size"] * table["sector"]
            want = _int(self.system.get(key)) * GIB
            if abs(size - want) > LAYOUT_SLACK:
                self.errors.append(f"{what % dev} is {gib(size)}, not {key} {self.system.get(key)}. {REINSTALL}")
        # The protected set: the chain under /, /boot, BIOS boot and ESP partitions, and the root VG's PVs.
        prot = set(chain) | {self.boot_dev}
        for p in table["parts"]:
            if p["type"] in (BIOS_BOOT, ESP):
                prot |= {n for n, d in o.devs.items() if (d.get("partuuid") or "").lower() == p["uuid"]}
        for pvname in o.vg_pvs.get(self.root_vg_uuid, []):
            prot |= {pvname} | set(o.ancestors(pvname))
        self.protected = prot - {self.root_disk}

    def _root_fs(self, root, crypt):
        if bool(crypt) != bool(self.system.get("encrypted")):
            self.errors.append(
                f"the root is {'encrypted' if crypt else 'not encrypted'}, and storage.system.encrypted is {str(bool(self.system.get('encrypted'))).lower()}. {REINSTALL}"
            )
        if root["fstype"] != self.system.get("fs"):
            self.errors.append(f"the root's filesystem is {root['fstype']}, not {self.system.get('fs')}. {REINSTALL}")

    def _boot(self):
        """Returns the device mounted at /boot, once /etc/fstab and the mounts agree on it."""
        o = self.o
        boot = [f for f in o.fstab if f.get("target") == "/boot"]
        mounted = [m for m in o.mounts if m["target"] == "/boot"]
        if not boot:
            self.errors.append("/boot is not in /etc/fstab: it can't be told from the drive's other partitions")
            return None
        if not mounted:
            self.errors.append("/boot is in /etc/fstab but not mounted: mount it, then run again")
            return None
        dev = o.by_tag(boot[0].get("source"))
        if dev != mounted[0]["source"]:
            self.errors.append(
                f"/boot in /etc/fstab ({boot[0].get('source')}) isn't the device mounted there ({mounted[0]['source']})"
            )
            return None
        return dev

    def _members(self, md):
        """Returns an array's members on each present system drive, and its members anywhere else."""
        o = self.o
        on, stray = {}, []
        for m in sorted(o.md[md]["members"]):
            disks = o.disks_under(m)
            did = o.drive_of.get(disks[0]) if len(disks) == 1 else None
            if o.devs.get(m, {}).get("type") != "part" or did not in self.sys_ids:
                stray.append(m)
            else:
                on.setdefault(did, []).append(m)
        return on, stray

    def _protect_mirror(self, root, chain, types, raid):
        """Checks the root, /boot and the boot partitions of a mirrored system are the install's, and protects them."""
        o = self.o
        a = self.system["on"]
        if any(d not in o.drives for d in self.sys_ids):
            return
        present = self.sys_present = [d for d in self.sys_ids if o.drives[d]["dev"]]
        self.sys_devs = [o.drives[d]["dev"] for d in present]
        if not raid:
            self.errors.append(f"the root isn't on an md array, and storage.system.on {a} names an array. {REINSTALL}")
            return
        if len(raid) != 1:
            self.errors.append(
                f"the root sits on {len(raid)} md arrays ({', '.join(raid)}); one is expected. {REINSTALL}"
            )
            return
        md = self.root_md = raid[0]
        level = sorted({types[md], o.md[md]["level"]} - {"raid1"})
        if level:
            self.errors.append(f"the root's array {md} is {level[0]}, not RAID1. {REINSTALL}")
            return
        on, stray = self._members(md)
        if not on:
            self.errors.append(
                f"the root's array {md} has no member on a drive of the array {a} ({', '.join(self.sys_ids)}): the running root isn't "
                f"the system the host file describes. {REINSTALL}"
            )
            return
        for m in stray:
            disks = o.disks_under(m)
            self.errors.append(
                f"the root's array {md} has the member {m} on {o.drive_of.get(disks[0], disks[0]) if disks else 'no drive'}, which isn't a drive of the array {a}. {REINSTALL}"
            )
            return
        for did in present:
            if len(on.get(did, [])) > 1:
                self.errors.append(
                    f"the root's array {md} has {len(on[did])} members on {did}; one is expected. {REINSTALL}"
                )
                return
            if not on.get(did) and not o.md[md]["degraded"]:
                self.errors.append(
                    f"the root's array {md} has no member on {did}, a drive of the array {a}, and isn't degraded. {REINSTALL}"
                )
                return
        disks = [n for n in chain if types[n] == "disk"]
        if set(disks) - set(self.sys_devs):
            self.errors.append(
                f"the disks under / are {', '.join(sorted(disks))}, not the drives of the array {a} ({', '.join(self.sys_ids)}). {REINSTALL}"
            )
            return
        lvm = [n for n in chain if types[n] == "lvm"]
        crypt = [n for n in chain if types[n] == "crypt"]
        under = crypt[0] if crypt else md
        if (
            not lvm
            or len(crypt) > 1
            or o.parents[lvm[0]] != [under]
            or o.parents[under]
            and under != md
            and o.parents[under] != [md]
        ):
            self.errors.append(f"the root isn't a logical volume on the array {md}. {REINSTALL}")
            return
        self.root_pv = under
        pv = o.pvs.get(under)
        if not pv:
            self.errors.append(f"the root's physical volume {under} isn't in pvs")
            return
        self.root_vg_uuid = pv["vg_uuid"]
        self.root_luks = md if crypt else None
        self._root_fs(root, crypt)
        self.sys_tables = {}
        blank = []
        for did in present:
            table = o.drives[did]["table"]
            if not table and o.md[md]["degraded"]:
                # A drive with no partition table while the root's array runs without it: a replacement not yet
                # partitioned. It is held as a drive that isn't there, and nothing plans an action on it.
                blank.append(did)
                continue
            if not table or table["label"] != "gpt":
                self.errors.append(
                    f"{o.drives[did]['dev']} ({did}) has {f'a {table["label"]} partition table' if table else 'no partition table'}, not GPT. {REINSTALL}"
                )
                return
            self.sys_tables[did] = table
        self.sys_present = [d for d in present if d not in blank]
        self.boot_dev = self._boot()
        if not self.boot_dev:
            return
        boot_on, boot_stray = self._members(self.boot_dev) if self.boot_dev in o.md else ({}, [self.boot_dev])
        if (
            o.devs[self.boot_dev]["type"] != "raid1"
            or o.md[self.boot_dev]["level"] != "raid1"
            or boot_stray
            or any(
                len(boot_on.get(d, [])) > 1 or not boot_on.get(d) and not o.md[self.boot_dev]["degraded"]
                for d in present
            )
        ):
            self.errors.append(
                f"/boot ({self.boot_dev}) isn't a RAID1 array of one partition on each drive of the array {a}. {REINSTALL}"
            )
            return
        for did in self.sys_present:
            table = self.sys_tables[did]
            if not any(p["type"] in (BIOS_BOOT, ESP) for p in table["parts"]):
                self.errors.append(f"{o.drives[did]['dev']} ({did}) has no BIOS boot or EFI partition. {REINSTALL}")
            by_n = {p["n"]: p for p in table["parts"]}
            for dev, key, what in (
                (boot_on.get(did), "boot_gib", "/boot (%s)"),
                (on.get(did), "root_gib", "the root's partition (%s)"),
            ):
                if not dev:
                    continue
                size = by_n[o.devs[dev[0]]["partn"]]["size"] * table["sector"]
                want = _int(self.system.get(key)) * GIB
                if abs(size - want) > LAYOUT_SLACK:
                    self.errors.append(f"{what % dev[0]} is {gib(size)}, not {key} {self.system.get(key)}. {REINSTALL}")
        # The protected set: the arrays under /, /boot and /boot/efi with every partition their superblocks name,
        # the BIOS boot and EFI partitions of every system drive, and the root's volume group's physical volumes.
        prot = set(chain) | {self.boot_dev} | set(o.ancestors(self.boot_dev))
        for m in [m for m in o.mounts if m["target"] == "/boot/efi" and m["source"] in o.devs]:
            prot |= {m["source"]} | set(o.ancestors(m["source"]))
        for table in self.sys_tables.values():
            for p in table["parts"]:
                if p["type"] in (BIOS_BOOT, ESP):
                    for n in [n for n, d in o.devs.items() if (d.get("partuuid") or "").lower() == p["uuid"]]:
                        prot |= {n} | set(o.descendants(n))
        for pvname in o.vg_pvs.get(self.root_vg_uuid, []):
            prot |= {pvname} | set(o.ancestors(pvname))
        self.sys_arrays = {o.md[n]["uuid"] for n in prot if n in o.md}
        prot |= {x for e in o.arrays if e["uuid"] in self.sys_arrays for x in e["devices"] if x in o.devs}
        self.protected = prot - set(self.sys_devs)
        # Not whole: a drive gone, or an array on the system drives degraded, recovering or missing a member.
        self.sys_hold = [f"the drive {d} isn't on the host" for d in self.sys_ids if d not in present]
        self.sys_hold += [f"{o.drives[d]['dev']} ({d}) is blank, with no partition table" for d in blank]
        for n, m in sorted(o.md.items()):
            if (
                m["degraded"]
                and m["members"]
                and all(set(o.disks_under(x)) <= set(self.sys_devs) for x in m["members"])
            ):
                self.sys_hold.append(
                    f"{m['name']} ({n}) is degraded, recovering or misses a member (has {', '.join(sorted(m['members']))})"
                )
        if self.sys_hold:
            self.notes.append(
                f"the system array {a} isn't whole: {'; '.join(self.sys_hold)}. Nothing on its drives changes this run: replace the "
                f"drive with {REPLACE}, or let the recovery finish, then run again"
            )

    def _kernel_vs_disk(self):
        o = self.o
        for did, info in sorted(o.drives.items()):
            dev = info["dev"]
            table = info["table"]
            disk = {p["n"]: p for p in (table["parts"] if table else [])}
            kernel = {o.devs[c]["partn"]: c for c in o.children.get(dev, []) if o.devs[c]["type"] == "part"}
            for n, c in sorted(kernel.items(), key=lambda x: x[1]):
                if n not in disk:
                    self.errors.append(
                        f"{c} is in the kernel but not in the partition table of {did}: a partition change "
                        "didn't reach the kernel, or the reverse; reboot, then run again"
                    )
                    continue
                start = disk[n]["start"] * table["sector"]
                size = disk[n]["size"] * table["sector"]
                if _int(o.devs[c].get("start")) * 512 != start:
                    self.errors.append(
                        f"{c} starts at byte {_int(o.devs[c].get('start')) * 512} in the kernel and at byte {start} in the partition table; run "
                        f"`partx -u {dev}` or reboot, then run again"
                    )
                elif o.devs[c]["size"] != size:
                    self.errors.append(
                        f"{c} is {gib(o.devs[c]['size'])} in the kernel and {gib(size)} in the partition table; run `partx -u {dev}` "
                        "or reboot, then run again"
                    )
            for n, p in sorted(disk.items()):
                if n not in kernel:
                    self.errors.append(
                        f"partition {p['n']} of {did} is in the partition table but not in the kernel; run "
                        f"`partx -u {dev}` or reboot, then run again"
                    )

    # --- The walk: per declared volume group, which layers exist and are kept.
    def _walk_all(self):
        o = self.o
        self.keep = set()
        self.keep_vgs = set()
        self.keep_luks = set()
        self.keep_arrays = set(self.sys_arrays)
        self.wipe = {}
        self.new_table = set()
        self.hw_devs = {i["dev"] for i in o.drives.values() if i["dev"]}
        self.part_dev = {}
        for did, info in o.drives.items():
            for p in (info["table"] or {}).get("parts", []):
                found = [
                    n for n in o.children.get(info["dev"], []) if (o.devs[n].get("partuuid") or "").lower() == p["uuid"]
                ]
                self.part_dev[(did, p["n"])] = found[0] if found else None
        names = {}
        for did, info in sorted(o.drives.items()):
            for p in (info["table"] or {}).get("parts", []):
                if p["name"]:
                    names.setdefault(p["name"], []).append((did, p["n"]))
        for name, where in sorted(names.items()):
            dids = [did for did, n in where]
            mirror = self.mirrored and set(dids) <= set(self.sys_ids) and len(set(dids)) == len(dids)
            if len(where) > 1 and not mirror:
                self.errors.append(
                    f"the GPT name {name} is on {' and '.join(f'{did} partition {n}' for did, n in where)}: rename or remove one by hand"
                )
        self.roles = self._roles()
        for did, role in sorted(self.roles.items()):
            info = o.drives[did]
            if role[0] in ("slices", "member", "unmentioned") and self._holds(did):
                if role[0] == "slices" and info["table"] and info["table"]["label"] == "gpt":
                    continue
                if role[0] == "member" and self._member_of_declared(did, role[1]):
                    continue
                self.wipe[did] = self._holdings(did)
            if role[0] == "slices" and (did in self.wipe or not info["table"]):
                self.new_table.add(did)
        self.stacks = [self._walk(v, s) for v, s in sorted(self.vgs.items())]

    def _roles(self):
        sd = self.system.get("on")
        roles = {did: ("unmentioned",) for did in self.o.drives}
        for did in self.sys_ids:
            roles[did] = ("system",)
        for a, spec in self.arrays.items():
            if a == sd:
                continue
            for m in spec.get("drives", []):
                roles[m] = ("member", a)
        for v, spec in self.vgs.items():
            on = spec.get("on")
            if on in self.arrays or on == sd or on not in roles:
                continue
            roles[on] = ("slices",) if spec.get("size_gib") else ("whole", v)
        return roles

    def _holds(self, did):
        o = self.o
        dev = o.drives[did]["dev"]
        return bool(
            o.drives[did]["table"] or o.devs[dev].get("fstype") or o.devs[dev].get("mixed") or o.children.get(dev)
        )

    def _holdings(self, did):
        o = self.o
        info = o.drives[did]
        dev = info["dev"]
        held = []
        if info["table"]:
            held.append(f"a {info['table']['label']} partition table")
        if o.devs[dev].get("fstype"):
            held.append(o.devs[dev]["fstype"])
        if o.devs[dev].get("mixed"):
            held.append(f"mixed signatures ({', '.join(o.devs[dev]['mixed'])})")
        for p in (info["table"] or {}).get("parts", []):
            pd = self.part_dev.get((did, p["n"]))
            what = (o.devs[pd].get("fstype") or ", ".join(o.devs[pd].get("mixed") or [])) if pd else ""
            held.append(f"partition {p['n']}{f' ({p["name"]})' if p['name'] else ''}{': ' + what if what else ''}")
        return held

    def _declared_array(self, a):
        """Returns the UUID every member of a declared array carries a superblock of, by that name, or None."""
        o = self.o
        sbs = [o.member_sb.get(o.drives[m]["dev"]) for m in self.arrays[a].get("drives", [])]
        uuids = {sb["uuid"] for sb in sbs if sb and sb["suffix"] == a}
        if len(uuids) == 1 and all(sb and sb["suffix"] == a for sb in sbs):
            return uuids.pop()
        return None

    def _member_of_declared(self, did, a):
        o = self.o
        dev = o.drives[did]["dev"]
        sb = o.member_sb.get(dev)
        if o.drives[did]["table"] or not sb:
            return False
        return sb["uuid"] == self._declared_array(a)

    def _walk(self, v, spec):
        o = self.o
        st = {
            "vg": v,
            "enc": bool(spec.get("encrypted")),
            "on": spec.get("on"),
            "size_gib": spec.get("size_gib"),
            "base": None,
            "kind": None,
            "skip": False,
            "create": [],
            "replaces": [],
            "top": None,
            "mapper": None,
            "pv": None,
            "part": None,
        }
        on = st["on"]
        if self.mirrored and on == self.system.get("on"):
            st["kind"] = "mirror"
            st["base"] = self._mirror_base(v, st)
        elif on in self.arrays:
            st["kind"] = "array"
            st["base"] = self._array_base(on, st)
        elif on == self.system.get("on") or st["size_gib"]:
            st["kind"] = "slice"
            st["base"] = self._slice_base(v, st)
        else:
            st["kind"] = "whole"
            st["base"] = o.drives[on]["dev"]
            if self._protected_base(st):
                return st
            if on in self.wipe or self._whole_needs_wipe(on):
                self.wipe.setdefault(on, self._holdings(on))
                st["create"] = (["luks"] if st["enc"] else []) + ["vg"]
                return st
        if st["skip"]:
            return st
        if st["base"] and self._protected_base(st):
            return st
        if not st["base"]:
            st["create"] = ["base"] + (["luks"] if st["enc"] else []) + ["vg"]
            return st
        self.keep.add(st["base"])
        top = st["base"]
        luks = o.luks.get(top) if o.devs[top].get("fstype") == "crypto_LUKS" else None
        if luks:
            mappers = [c for c in o.children.get(top, []) if o.devs[c]["type"] == "crypt"]
            if not mappers and not (st["enc"] and luks["label"] == v):
                self.notes.append(
                    f"{v}: the LUKS volume on {top} is closed and not kept; it is erased without being opened"
                )
                st["create"] = (["luks"] if st["enc"] else []) + ["vg"]
                return st
            if not mappers:
                self._unknown(
                    st,
                    f"the LUKS volume on {top} is closed; would open it; its contents are unknown until then",
                    f"the LUKS volume on {top} is still closed after prepare: open it by hand, or take {v} out of "
                    "the host file",
                )
                return st
            if len(mappers) > 1:
                self.errors.append(f"{v}: the LUKS volume on {top} is open twice ({', '.join(mappers)})")
                return st
            if st["enc"] and luks["label"] == v:
                self.keep.add(mappers[0])
                self.keep_luks.add(top)
                st["mapper"] = mappers[0]
                top = mappers[0]
            else:
                st["create"] = (["luks"] if st["enc"] else []) + ["vg"]
                return st
        elif st["enc"]:
            self._content(st, top)
            st["create"] = ["luks", "vg"]
            return st
        st["top"] = top
        pv = o.pvs.get(top)
        if pv and pv.get("vg_name") == v and o.vg_pvs.get(pv["vg_uuid"]) == [top]:
            self.keep_vgs.add(pv["vg_uuid"])
            st["pv"] = pv
            if top not in o.pvs_listed:
                self._act("add_to_devices_file", top, device=top, devs=[top])
            return st
        if pv and pv.get("vg_name") == v:
            beyond = ", ".join(x for x in o.vg_pvs.get(pv["vg_uuid"], []) if x != top)
            self.notes.append(
                f"{v}: the volume group also spans {beyond}, beyond {st['on']}: it is removed with its volumes and "
                f"made again on {st['on']}"
            )
        self._content(st, top)
        st["create"] = ["vg"]
        return st

    def _protected_base(self, st):
        hit = sorted(({st["base"]} | set(self.o.descendants(st["base"]))) & self.protected)
        if hit:
            self.errors.append(
                f"{st['vg']}: {hit[0]} is protected (the root, /boot or the root's volume group): it is never changed; "
                "move it off by hand"
            )
            st["skip"] = True
        return bool(hit)

    def _content(self, st, dev):
        o = self.o
        f = o.devs[dev].get("fstype")
        if f == "LVM2_member" and dev not in o.pvs:
            self.errors.append(f"wipefs finds an LVM signature on {dev} that pvs doesn't list: check it by hand")
        elif f == "LVM2_member" and not o.pvs[dev].get("vg_name"):
            st["replaces"].append("a physical volume in no volume group")
        elif f == "linux_raid_member" and not any(dev in e["devices"] for e in o.arrays):
            self.errors.append(
                f"wipefs finds an md signature on {dev} that mdadm --examine doesn't list: check it by hand"
            )
        elif f and f not in ("LVM2_member", "linux_raid_member", "crypto_LUKS"):
            st["replaces"].append(f)
        elif o.devs[dev].get("mixed"):
            st["replaces"].append(f"mixed signatures ({', '.join(o.devs[dev]['mixed'])})")

    def _unknown(self, st, note, error):
        if self.o.check_mode:
            self._hold(st, note)
        else:
            self.errors.append(f"{st['vg']}: {error}")
            self._hold(st, None)

    def _hold(self, st, note):
        """Skips a stack and keeps everything on its base; note, when given, says why."""
        st["skip"] = True
        if note:
            self.notes.append(f"{st['vg']}: {note}")
        if st["base"]:
            self.keep |= {st["base"]} | set(self.o.descendants(st["base"]))
            self.keep_luks |= {st["base"]} | set(self.o.descendants(st["base"]))
            for c in [st["base"]] + self.o.descendants(st["base"]):
                p = self.o.pvs.get(c)
                if p and p.get("vg_uuid"):
                    self.keep_vgs.add(p["vg_uuid"])

    def _whole_needs_wipe(self, did):
        o = self.o
        dev = o.drives[did]["dev"]
        return (
            bool(o.drives[did]["table"])
            or bool(o.devs[dev].get("mixed"))
            or o.devs[dev].get("fstype") not in (None, "", "crypto_LUKS", "LVM2_member")
        )

    def _slice_base(self, v, st):
        o = self.o
        did = st["on"]
        if did in self.wipe or not o.drives[did]["table"] or o.drives[did]["table"]["label"] != "gpt":
            return None
        want = TYPE_LUKS if st["enc"] else TYPE_LVM
        for p in o.drives[did]["table"]["parts"]:
            if p["name"] == v and p["type"] == want:
                st["part"] = p
                return self.part_dev.get((did, p["n"]))
        return None

    def _array_base(self, a, st):
        o = self.o
        members = [o.drives[m]["dev"] for m in self.arrays[a].get("drives", [])]
        sbs = [o.member_sb.get(m) for m in members]
        ours = [sb for sb in sbs if sb and sb["suffix"] == a]
        if not ours:
            return None
        u = self._declared_array(a)
        if not u:
            self.errors.append(
                f"{st['vg']}: the members of the array {a} disagree: "
                f"{', '.join(f'{m} {sb["uuid"] if sb else "no superblock"}' for m, sb in zip(members, sbs))}. "
                "Check them by hand (mdadm --examine)"
            )
            st["skip"] = True
            return None
        e = [e for e in o.arrays if e["uuid"] == u][0]
        if set(e["devices"]) != set(members):
            self.errors.append(
                f"{st['vg']}: the array {a} is on {', '.join(sorted(e['devices']))}, and the host file says {', '.join(sorted(members))}: changing an array's drives is "
                "done by hand"
            )
            st["skip"] = True
            return None
        self.keep_arrays.add(u)
        self.keep |= set(members)
        md = [n for n, m in o.md.items() if m["uuid"] == u]
        if not md:
            self._unknown(
                st,
                f"the array {a} is on its drives but not assembled; would assemble it; its contents are "
                "unknown until then",
                f"the array {a} is on its drives but still not assembled after prepare: assemble it by hand "
                "(mdadm --assemble --scan)",
            )
            return None
        info = o.md[md[0]]
        if info["degraded"] or set(info["members"]) != set(members):
            st["base"] = md[0]
            self._hold(
                st,
                f"the array {a} ({md[0]}) is degraded, recovering or misses a member (has {', '.join(sorted(info['members'])) or 'none'}): nothing on it "
                "changes this run; replace the drive by hand or let the recovery finish, then run again",
            )
        return md[0]

    def _mirror_base(self, v, st):
        """Returns the array of a volume group on the system array: a partition named <vg> on each system drive, all of
        them in one array named <vg>. While the system array isn't whole, the one array named <vg> that runs on them
        is held. Partitions named <vg> that are less than that are deleted and made again only when nothing is on any
        of them; one that holds a superblock, a LUKS header or a signature may be the only copy left, and is refused."""
        o = self.o
        parts = {}
        for did in self.sys_present:
            for p in self.sys_tables[did]["parts"]:
                if p["name"] == v:
                    parts.setdefault(did, []).append(p)
        devs = {did: self.part_dev.get((did, ps[0]["n"])) for did, ps in parts.items() if len(ps) == 1}
        found = [e for e in o.arrays if e["suffix"] == v and set(e["devices"]) & set(devs.values())]
        running = [n for n, m in o.md.items() if len(found) == 1 and m["uuid"] == found[0]["uuid"]]
        if self.sys_hold:
            accepted = bool(running)
        else:
            accepted = (
                set(parts) == set(self.sys_present)
                and all(len(ps) == 1 and ps[0]["type"] == TYPE_RAID for ps in parts.values())
                and all(devs.values())
                and len(found) == 1
                and set(found[0]["devices"]) == set(devs.values())
            )
        if not accepted:
            held, named, holding = [], [], False
            for did in self.sys_present:
                for p in parts.get(did, []):
                    what = self._carries(self.part_dev.get((did, p["n"])))
                    holding = holding or bool(what)
                    named.append(f"{did} partition {p['n']}: {what or 'nothing'}")
                    held.append(named[-1])
                if did not in parts:
                    held.append(f"{did}: no partition named {v}")
            if holding:
                self.errors.append(
                    f"{v}: the partitions named {v} aren't one mirror on every drive of the array {st['on']}, and they "
                    f"hold something: {'; '.join(held)}. Nothing on them is deleted: check them by hand, or take {v} out of "
                    "the host file to have them removed"
                )
                st["skip"] = True
            elif parts and not self.sys_hold:
                self.notes.append(
                    f"{v}: the partitions named {v} ({'; '.join(named)}) aren't one mirror on every drive of the array {st['on']}, and "
                    "nothing is on them; they are deleted and made again"
                )
            return None
        u = found[0]["uuid"]
        self.keep_arrays.add(u)
        if self.sys_hold:
            # The system array isn't whole: keep the mirror of v that runs; a change is refused at the end.
            self.keep |= set(found[0]["devices"]) & set(devs.values())
            st["base"] = running[0]
            self._hold(st, None)
            luks = o.luks.get(running[0]) if o.devs[running[0]].get("fstype") == "crypto_LUKS" else None
            if st["enc"] and not (luks and luks["label"] == v):
                self.held_asks.append(f"{v} encrypted")
            elif not st["enc"] and luks:
                self.held_asks.append(f"{v} unencrypted")
            return running[0]
        self.keep |= set(devs.values())
        if not running:
            self._not_assembled(st)
            return None
        return running[0]

    def _carries(self, dev):
        """Says what is on a partition: an md superblock, a LUKS header, a signature, or "" for nothing."""
        o = self.o
        if not dev:
            return ""
        arrays = [e["name"] for e in o.arrays if dev in e["devices"]]
        if arrays:
            return "the md superblock of " + arrays[0]
        d = o.devs[dev]
        if d.get("fstype") == "crypto_LUKS":
            label = (o.luks.get(dev) or {}).get("label")
            return "a LUKS header labelled " + label if label else "a LUKS header with no label"
        if d.get("fstype"):
            return d["fstype"]
        if d.get("mixed"):
            return f"mixed signatures ({', '.join(d['mixed'])})"
        return "something open on it" if o.children.get(dev) else ""

    def _not_assembled(self, st):
        self._unknown(
            st,
            f"the array {st['vg']} is on its partitions but not assembled; would assemble it; its contents are "
            "unknown until then",
            f"the array {st['vg']} is on its partitions but still not assembled after prepare: assemble it by hand "
            "(mdadm --assemble --scan)",
        )

    # --- Removal: everything on hardware drives that no kept layer accounts for.
    def _on_hw(self, dev):
        disks = self.o.disks_under(dev)
        return bool(disks) and all(d in self.hw_devs for d in disks)

    def _removals(self):
        o = self.o
        destroyed = set()
        headers = set()
        gone = set()
        removed_vgs = []
        for uuid, vg in sorted(o.vgs.items(), key=lambda x: x[1]["vg_name"]):
            pvs = o.vg_pvs.get(uuid, [])
            if uuid == self.root_vg_uuid:
                continue
            on = [p for p in pvs if self._on_hw(p)]
            if not on:
                if vg["vg_name"] in self.vgs:
                    self.errors.append(
                        f"a volume group named {vg['vg_name']} is on {', '.join(pvs)}, outside hardware.drives"
                    )
                continue
            if len(on) != len(pvs):
                self.errors.append(
                    f"the volume group {vg['vg_name']} has physical volumes outside hardware.drives ({', '.join(sorted(set(pvs) - set(on)))}): it is never "
                    "changed; move or remove it by hand"
                )
                continue
            if uuid in self.keep_vgs:
                continue
            removed_vgs.append(uuid)
            for p in pvs:
                if p not in o.pvs_listed:
                    self._act("add_to_devices_file", p, device=p, devs=[p])
            self._act("retire_pool", vg["vg_name"], vg=vg["vg_name"], undefine=vg["vg_name"] not in self.vgs, devs=[])
            self._act("remove_vg", vg["vg_name"], vg=vg["vg_name"], vg_uuid=uuid, pvs=pvs, devs=list(pvs))
        self._in_use(removed_vgs, "removed")
        for n, d in sorted(o.devs.items()):
            if d["type"] == "crypt" and self._on_hw(n) and n not in self.keep and n not in self.protected:
                self._act("close_luks", os.path.basename(n), mapper=os.path.basename(n), devs=[n])
                destroyed |= {n} | set(o.descendants(n))
                gone |= {n} | set(o.descendants(n))
        for n, d in sorted(o.devs.items()):
            if (
                d.get("fstype") == "crypto_LUKS"
                and self._on_hw(n)
                and n not in self.keep_luks
                and n not in self.protected
            ):
                lk = o.luks.get(n, {})
                self._act(
                    "erase_luks",
                    n,
                    device=n,
                    uuid=lk.get("uuid"),
                    label=lk.get("label"),
                    keyfile=lk.get("label")
                    if re.fullmatch(r"[A-Za-z0-9+_.-]+", lk.get("label") or "")
                    and lk.get("label") not in self._encrypted_names()
                    else None,
                    dev_type=o.devs[n]["type"],
                    devs=[n],
                )
                destroyed |= {n} | set(o.descendants(n))
                gone |= set(o.descendants(n))
                headers.add(n)
        self._crypttab([a for a in self.actions if a["action"] == "erase_luks"])
        for e in o.arrays:
            on = [m for m in e["devices"] if m in o.devs and self._on_hw(m)]
            if not on or e["uuid"] in self.keep_arrays:
                continue
            if len(on) != len(e["devices"]):
                self.errors.append(
                    f"the md array {e['name']} has members outside hardware.drives ({', '.join(sorted(set(e['devices']) - set(on)))}): remove it by hand"
                )
                continue
            md = [n for n, m in o.md.items() if m["uuid"] == e["uuid"]]
            self._act(
                "stop_array",
                md[0] if md else e["name"],
                uuid=e["uuid"],
                md=md[0] if md else None,
                md_path="/dev/disk/by-id/md-uuid-" + e["uuid"],
                members=e["devices"],
                member_paths=[self._stable(m) for m in e["devices"]],
                devs=(md[:1] + e["devices"]),
            )
            for x in md[:1] + e["devices"]:
                destroyed |= {x} | set(o.descendants(x))
                gone |= {x} | set(o.descendants(x))
        for did, info in sorted(o.drives.items()):
            if did in self.wipe:
                continue
            for p in (info["table"] or {}).get("parts", []):
                pd = self.part_dev.get((did, p["n"]))
                if pd in self.keep or pd in self.protected:
                    continue
                self._act(
                    "delete_partition",
                    f"{did}:{p['n']}",
                    drive=did,
                    number=p["n"],
                    partuuid=p["uuid"],
                    devs=[pd] if pd else [],
                )
                if pd:
                    destroyed |= {pd} | set(o.descendants(pd))
                    gone |= {pd} | set(o.descendants(pd))
        for did, held in sorted(self.wipe.items()):
            dev = o.drives[did]["dev"]
            parts = [self.part_dev.get((did, p["n"])) for p in (o.drives[did]["table"] or {}).get("parts", [])]
            self._act(
                "wipe_drive",
                did,
                drive=did,
                device="/dev/disk/by-id/" + did,
                holds=held,
                partition_paths=[
                    "/dev/disk/by-partuuid/" + p["uuid"]
                    for p in (o.drives[did]["table"] or {}).get("parts", [])
                    if self.part_dev.get((did, p["n"]))
                ],
                devs=[dev] + [x for x in parts if x],
            )
            destroyed |= {dev} | set(o.descendants(dev))
            gone |= {dev} | set(o.descendants(dev))
        self._never_destroyed(gone, headers)
        for n in sorted(destroyed):
            if o.devs[n]["mounts"]:
                self.errors.append(
                    f"{n} is mounted at {', '.join(o.devs[n]['mounts'])} and would be removed: unmount it, or declare what holds it"
                )
        for dev in self.sys_devs:
            if dev in destroyed:
                self.errors.append(f"a removal would reach the system drive {dev}; nothing was planned")

    def _stable(self, dev):
        """Returns a by-id path for a whole hardware drive, a by-partuuid path for a partition, else the kernel name."""
        o = self.o
        if dev in o.drive_of:
            return "/dev/disk/by-id/" + o.drive_of[dev]
        pu = o.devs.get(dev, {}).get("partuuid")
        return "/dev/disk/by-partuuid/" + pu.lower() if pu else dev

    def _never_destroyed(self, gone, headers):
        """Refuses a removal that reaches a kept or protected device, or a device other than an LV that a VM names."""
        o = self.o
        layers = self.keep_luks | {p for u in self.keep_vgs for p in o.vg_pvs.get(u, [])}
        rebuilt = {st["base"] for st in self.stacks if st["base"] and set(st["create"]) & {"luks", "vg"}}
        for e in o.arrays:
            if e["uuid"] in self.keep_arrays:
                layers |= set(e["devices"]) | {n for n, m in o.md.items() if m["uuid"] == e["uuid"]} - rebuilt
        for n in sorted((gone & (self.keep | layers)) | (headers & layers)):
            self.errors.append(f"{n} is kept, and a removal would reach it; nothing was planned")
        for n in sorted((gone | headers) & self.protected):
            self.errors.append(
                f"{n} is protected (the root, /boot or the root's volume group), and a removal would "
                "reach it; nothing was planned"
            )
        lv_paths = {lv.get(k) for lv in o.lvs for k in ("lv_path", "lv_dm_path")}
        for vm, disks in sorted(o.domains.items()):
            for dev in disks:
                if dev not in lv_paths and dev in gone | headers:
                    self.errors.append(
                        f"{dev} is used by the VM {vm} and would be removed. Stop what uses it first; "
                        "removing VMs is OpenTofu's"
                    )

    def _crypttab(self, erased):
        inside = False
        for line in self.o.crypttab.splitlines():
            if line.strip() == CRYPTTAB_BEGIN:
                inside = True
            elif line.strip() == CRYPTTAB_END:
                inside = False
            elif not inside and line.strip() and not line.lstrip().startswith("#"):
                fields = line.split()
                if len(fields) < 2:
                    continue
                src = re.sub(r"^(UUID=|/dev/disk/by-uuid/)", "", fields[1])
                dev = self.o.by_tag(fields[1]) if "=" in fields[1] else self.o.canon(fields[1])
                drop = shlex.quote("/^" + re.sub(r"([\\.\[\]*^$/])", r"\\\1", fields[0]) + "[[:space:]]/d")
                for a in erased:
                    if dev == a["device"] or src.lower() == (a["uuid"] or "").lower():
                        self.errors.append(
                            f'/etc/crypttab line "{line.strip()}" outside the storage role\'s block opens '
                            f"{a['device']}, which the run would erase. If nothing needs that volume, delete the line "
                            f"on the host and run again: sed -i {drop} /etc/crypttab"
                        )

    def _encrypted_names(self):
        return {v for v, s in self.vgs.items() if s.get("encrypted")}

    def _in_use(self, uuids, why):
        o = self.o
        for uuid in uuids:
            vg = o.vgs[uuid]["vg_name"]
            busy = []
            for lv in o.lvs:
                if lv.get("vg_uuid") != uuid:
                    continue
                if lv.get("lv_attr", "")[:1] == "p":
                    self.errors.append(
                        f"the volume group {vg} has an interrupted pvmove ({lv['lv_name']}) and would be {why}: finish it "
                        "with `pvmove` first"
                    )
                    continue
                if len(lv.get("lv_attr", "")) > 5 and lv["lv_attr"][5] == "o":
                    paths = {lv.get("lv_path"), lv.get("lv_dm_path")} - {None, ""}
                    vms = sorted(vm for vm, disks in o.domains.items() if paths & set(disks))
                    mounts = [m["target"] for m in o.mounts if m["source"] in paths]
                    what = []
                    if vms:
                        what.append("VMs " + ", ".join(vms))
                    if mounts:
                        what.append("mounted at " + ", ".join(mounts))
                    if not what:
                        what.append("no VM references it" if o.libvirt else "libvirt isn't running, so VMs are unknown")
                    busy.append(f"{lv.get('lv_path') or lv['lv_name']} ({'; '.join(what)})")
            if busy:
                self.errors.append(
                    f"the volume group {vg} would be {why}, and these logical volumes are open: {', '.join(busy)}. Stop what "
                    "uses them first; removing VMs is OpenTofu's"
                )

    # --- Creation, bottom up, with slices placed on each drive.
    def _layout(self):
        for did in sorted({s["on"] for s in self.stacks if s["kind"] == "slice"}):
            self._place(did)
        self._mirror_sizes()
        if not self.errors:
            self._place_mirror()

    def _mirror_sizes(self):
        """Refuses a kept volume group on the system array whose partitions aren't the size the host file asks for: a
        mirror isn't resized in place. While the system array isn't whole, a held one's change is refused with the rest.
        While a system drive is gone, the rest of the drives can't be known, so only a size_gib is compared."""
        gone = len(self.sys_present) < len(self.sys_ids)
        for st in [s for s in self.stacks if s["kind"] == "mirror" and s["base"] and (not s["skip"] or self.sys_hold)]:
            v = st["vg"]
            if gone and not st["size_gib"]:
                continue
            for did in self.sys_present:
                table = self.sys_tables[did]
                p = next((p for p in table["parts"] if p["name"] == v), None)
                if not p:
                    continue
                align = max(1, MIB // table["sector"])
                if st["size_gib"]:
                    want = st["size_gib"] * GIB // table["sector"]
                    asked = gib(st["size_gib"] * GIB)
                else:
                    later = [
                        q["start"]
                        for d in self.sys_present
                        for q in self.sys_tables[d]["parts"]
                        if q["start"] > p["start"]
                        and (
                            self.part_dev.get((d, q["n"])) in self.keep
                            or self.part_dev.get((d, q["n"])) in self.protected
                        )
                    ]
                    end = min(later + [t["last"] + 1 for t in (self.sys_tables[d] for d in self.sys_present)]) - 1
                    want = end - p["start"] + 1
                    asked = f"the rest of the drives ({gib(want * table['sector'])})"
                if abs(p["size"] - want) >= align and st["skip"]:
                    self.held_asks.append(f"{v} from {gib(p['size'] * table['sector'])} to {asked}")
                    break
                if abs(p["size"] - want) >= align:
                    self.errors.append(
                        f"{v}: a volume group on the system array can't change size: its partitions are {gib(p['size'] * table['sector'])}, "
                        f"and the host file asks for {asked}. Take {v} out of the host file and run, then put it "
                        "back with the new size and run again; its volumes are lost"
                    )
                    break

    def _place_mirror(self):
        """Places each new volume group of the system array at the same partition number, start and end on every
        system drive, in space free on all of them, so the smaller drive sets the end. Nothing kept there moves."""
        o = self.o
        new = [s for s in self.stacks if s["kind"] == "mirror" and "base" in s["create"] and not s["skip"]]
        if not new:
            return
        dids = self.sys_present
        sectors = {o.devs[o.drives[d]["dev"]].get("log-sec") or self.sys_tables[d]["sector"] for d in dids}
        if len(sectors) != 1:
            self.errors.append(
                f"the drives of the array {self.system['on']} have different sector sizes ({', '.join(str(x) for x in sorted(sectors))}): mirror drives alike"
            )
            return
        sector = sectors.pop()
        align = max(1, MIB // sector)
        last = min(self.sys_tables[d]["last"] for d in dids)
        used, numbers = [], set()
        for d in dids:
            for p in self.sys_tables[d]["parts"]:
                pd = self.part_dev.get((d, p["n"]))
                if pd in self.keep or pd in self.protected:
                    used.append((p["start"], p["start"] + p["size"] - 1))
                    numbers.add(p["n"])

        def gaps():
            cur = align
            for a, b in sorted(used):
                if a > cur:
                    yield cur, a - 1
                cur = max(cur, b + 1)
            if cur <= last:
                yield cur, last

        def put(s, start, end):
            used.append((start, end))
            n = min(set(range(1, len(numbers) + 2)) - numbers)
            numbers.add(n)
            s["partuuids"] = []
            for d in dids:
                pu = str(uuidlib.uuid5(PARTUUID_NS, f"{d}:{s['vg']}:{start}:{end}"))
                s["partuuids"].append(pu)
                self._act(
                    "create_partition",
                    s["vg"],
                    vg=s["vg"],
                    drive=d,
                    drive_dev=o.drives[d]["dev"],
                    number=n,
                    start=start,
                    end=end,
                    typecode="fd00",
                    name=s["vg"],
                    partuuid=pu,
                    new_table=False,
                    devs=[],
                )

        for s in [s for s in new if s["size_gib"]]:
            want = s["size_gib"] * GIB // sector
            spot = next(((a + (-a) % align, b) for a, b in gaps() if b - (a + (-a) % align) + 1 >= want), None)
            if not spot:
                free = max((b - a + 1 for a, b in gaps()), default=0)
                self.errors.append(
                    f"the volume group {s['vg']} ({gib(s['size_gib'] * GIB)}) doesn't fit on the array {self.system['on']}: its largest free space is {gib(free * sector)}"
                )
                continue
            put(s, spot[0], spot[0] + want - 1)
        for s in [s for s in new if not s["size_gib"]]:
            tail = [g for g in gaps() if g[1] == last]
            start = tail[0][0] + (-tail[0][0]) % align if tail else None
            if start is None or (last - start + 1) * sector < GIB:
                self.errors.append(
                    f"the volume group {s['vg']}, which takes the rest of the array {self.system['on']}, has less than 1 GiB left"
                )
                continue
            put(s, start, last)

    def _creates(self):
        o = self.o
        for st in self.stacks:
            if not st["create"] or self.errors:
                continue
            v = st["vg"]
            base = self._base_path(st)
            if "base" in st["create"] and st["kind"] == "array":
                a = st["on"]
                self._act(
                    "create_array",
                    a,
                    name=a,
                    uuid=st["md_uuid"],
                    members=["/dev/disk/by-id/" + m for m in self.arrays[a]["drives"]],
                    devs=[o.drives[m]["dev"] for m in self.arrays[a]["drives"]],
                )
            if "base" in st["create"] and st["kind"] == "mirror":
                self._act(
                    "create_array",
                    v,
                    name=v,
                    uuid=st["md_uuid"],
                    members=["/dev/disk/by-partuuid/" + u for u in st["partuuids"]],
                    devs=[],
                )
            existing = [st["base"]] if st["base"] and "base" not in st["create"] else []
            mapper = st["mapper"] if "luks" not in st["create"] else None
            for x in [x for x in existing + [mapper] if x]:
                for n in [x] + o.descendants(x):
                    if o.devs[n]["mounts"]:
                        self.errors.append(
                            f"{v}: {n} is mounted at {', '.join(o.devs[n]['mounts'])} and would be overwritten: unmount it, or move "
                            "it off by hand"
                        )
            if self.errors:
                continue
            if "luks" in st["create"]:
                self._act("format_luks", v, vg=v, device=base, replaces=st["replaces"], devs=list(existing))
                self._act("open_luks", v, vg=v, device=base, devs=list(existing))
            self._act(
                "create_vg",
                v,
                vg=v,
                base=base,
                device=mapper or (None if st["enc"] else base),
                encrypted=st["enc"],
                replaces=[] if "luks" in st["create"] else st["replaces"],
                devs=[mapper] if mapper else list(existing),
            )

    def _held_changes(self):
        """Refuses a plan that would change the system drives while the system array isn't whole: an action on them,
        asked for in the host file or not (a stray partition), or a size or encryption change to a volume group held there."""
        if not self.sys_hold:
            return
        o = self.o
        vgs = {v for v, s in self.vgs.items() if s.get("on") == self.system.get("on")}
        changes = [
            a
            for a in self.actions
            if a.get("drive") in self.sys_ids
            or (a.get("vg") or a["target"]) in vgs
            or any(set(o.disks_under(d)) & set(self.sys_devs) for d in a.get("devs") or [] if d in o.devs)
        ]
        what = [f"{a['action']} {a['target']}" for a in self._ordered() if a in changes] + self.held_asks
        if what:
            self.errors.append(
                f"the system array {self.system['on']} isn't whole, so its drives don't change this run, and the plan would "
                f"change them ({', '.join(what)}): make it whole first with {REPLACE}, then run again"
            )

    def _base_path(self, st):
        if st["kind"] == "whole":
            return "/dev/disk/by-id/" + st["on"]
        if st["kind"] in ("array", "mirror"):
            if st["base"] and "base" not in st["create"]:
                return st["base"]
            if st["kind"] == "mirror":
                h = uuidlib.uuid5(PARTUUID_NS, f"md:{st['vg']}:{','.join(st['partuuids'])}").hex
            else:
                h = uuidlib.uuid5(PARTUUID_NS, f"md:{st['on']}:{','.join(self.arrays[st['on']]['drives'])}").hex
            st["md_uuid"] = ":".join(h[i : i + 8] for i in range(0, 32, 8))
            return "/dev/disk/by-id/md-uuid-" + st["md_uuid"]
        return "/dev/disk/by-partuuid/" + st["partuuid"]

    def _place(self, did):
        o = self.o
        info = o.drives[did]
        dev = info["dev"]
        sector = o.devs[dev].get("log-sec") or (info["table"] or {}).get("sector") or 512
        align = max(1, MIB // sector)
        table = None if did in self.new_table else info["table"]
        last = table["last"] if table else o.devs[dev]["size"] // sector - (34 if sector == 512 else 6)
        first = align
        mine = [s for s in self.stacks if s["kind"] == "slice" and s["on"] == did]
        items = []
        numbers = set()
        for p in (table or {}).get("parts", []):
            pd = self.part_dev.get((did, p["n"]))
            if pd not in self.keep and pd not in self.protected:
                continue
            cur = p["start"] + p["size"] - 1
            st = next((s for s in mine if s["part"] is p and not s["skip"]), None)
            item = {"n": p["n"], "name": p["name"], "start": p["start"], "cur": cur, "end": cur, "stack": st}
            if st and st["size_gib"]:
                want = st["size_gib"] * GIB // sector
                if abs(p["size"] - want) >= align:
                    item["end"] = p["start"] + want - 1
            items.append(item)
            numbers.add(p["n"])

        def next_start(after):
            return min([i["start"] for i in items if i["start"] > after] + [last + 1])

        unsized = [i for i in items if i["stack"] and not i["stack"]["size_gib"]]
        for i in unsized:
            end = next_start(i["start"]) - 1
            i["end"] = i["cur"] if abs(end - i["cur"]) < align else end
        for i in items:
            ns = next_start(i["start"])
            if i["end"] > i["cur"] and i["end"] >= ns:
                other = next(j for j in items if j["start"] == ns)
                self.errors.append(
                    f"the slice {i['stack']['vg']} can't grow to {gib((i['end'] - i['start'] + 1) * sector)} on {did}: partition {other['n']}{f' ({other["name"]})' if other['name'] else ''} is in the way"
                )

        def gaps():
            cur = first
            for a, b in sorted((i["start"], i["end"]) for i in items):
                if a > cur:
                    yield cur, a - 1
                cur = max(cur, b + 1)
            if cur <= last:
                yield cur, last

        def number():
            n = 1
            while n in numbers:
                n += 1
            numbers.add(n)
            return n

        def put(s, start, end):
            items.append({"n": 0, "name": s["vg"], "start": start, "cur": end, "end": end, "stack": s})
            s["partuuid"] = str(uuidlib.uuid5(PARTUUID_NS, f"{did}:{s['vg']}:{start}:{end}"))
            self._act(
                "create_partition",
                s["vg"],
                vg=s["vg"],
                drive=did,
                drive_dev=dev,
                number=number(),
                start=start,
                end=end,
                typecode="8309" if s["enc"] else "8e00",
                name=s["vg"],
                partuuid=s["partuuid"],
                new_table=did in self.new_table
                and not any(a["action"] == "create_partition" and a["drive"] == did for a in self.actions),
                devs=[],
            )

        new = [s for s in mine if "base" in s["create"] and not s["skip"]]
        unfit = []
        for s in [s for s in new if s["size_gib"]]:
            want = s["size_gib"] * GIB // sector
            spot = next(((a + (-a) % align, b) for a, b in gaps() if b - (a + (-a) % align) + 1 >= want), None)
            if spot:
                put(s, spot[0], spot[0] + want - 1)
            else:
                unfit.append(s)
        if unfit and unsized:
            u = unsized[0]
            pos = u["end"] + 1
            spots = []
            for s in reversed(unfit):
                want = s["size_gib"] * GIB // sector
                start = (pos - want) // align * align
                spots.insert(0, (s, start, start + want - 1))
                pos = start
            if (pos - u["start"]) * sector >= GIB:
                u["end"] = pos - 1
                for s, a, b in spots:
                    put(s, a, b)
                unfit = []
        for s in unfit:
            free = max((b - a + 1 for a, b in gaps()), default=0)
            self.errors.append(
                f"the slice {s['vg']} ({gib(s['size_gib'] * GIB)}) doesn't fit on {did}: its largest free space is {gib(free * sector)}"
            )
        for s in [s for s in new if not s["size_gib"]]:
            tail = [g for g in gaps() if g[1] == last]
            start = tail[0][0] + (-tail[0][0]) % align if tail else None
            if start is None or (last - start + 1) * sector < GIB:
                self.errors.append(f"the slice {s['vg']}, which takes the rest of {did}, has less than 1 GiB left")
                continue
            put(s, start, last)
        for i in items:
            if i["stack"] and i["n"]:
                i["stack"].update(
                    partuuid=i["stack"]["part"]["uuid"],
                    start=i["start"],
                    cur_end=i["cur"],
                    target_end=i["end"],
                    sector=sector,
                    number=i["n"],
                )

    # --- Resize: shrinks top down, then grows bottom up, each layer only where it differs.
    def _resizes(self):
        o = self.o
        resumes, shrinks, grows = [], [], []
        for st in self.stacks:
            if st["skip"] or not st["base"] or st["base"] not in self.keep:
                continue
            v, pv, mapper = st["vg"], st["pv"], st["mapper"]
            if pv and any(l.get("vg_uuid") == pv["vg_uuid"] and l.get("lv_attr", "")[:1] == "p" for l in o.lvs):
                resumes.append(("resume_pvmove", v, {"vg": v, "devs": []}))
                self.notes.append(f"{v}: a pvmove was interrupted; it is resumed, and the next run plans the rest")
                continue
            if st["kind"] == "slice":
                p_cur = (st["cur_end"] - st["start"] + 1) * st["sector"]
                p_t = (st["target_end"] - st["start"] + 1) * st["sector"]
            else:
                p_cur = p_t = o.devs[st["base"]]["size"]
            crypt = o.crypt.get(mapper) if mapper else None
            off = crypt["offset"] if crypt else 0
            lsec = (o.luks.get(st["base"]) or {}).get("sector") or 512
            l_cur = crypt["size"] if crypt else None
            if crypt and l_cur > p_cur - off:
                self.errors.append(f"{v}: the LUKS volume {mapper} is larger than its device allows; check it by hand")
                continue
            top_cur = l_cur if crypt else p_cur
            if pv:
                ext = _int(o.vgs[pv["vg_uuid"]]["vg_extent_size"])
                pe_start, n_cur, alloc = _int(pv["pe_start"]), _int(pv["pv_pe_count"]), _int(pv["pv_pe_alloc_count"])
                if pe_start + n_cur * ext > top_cur:
                    self.errors.append(
                        f"{v}: the physical volume {st['top']} is larger than its device; check it by hand"
                    )
                    continue
            part = dict(
                vg=v,
                drive=st["on"],
                number=st.get("number"),
                partuuid=st.get("partuuid"),
                start=st.get("start"),
                end=st.get("target_end"),
                sector=st.get("sector"),
                name=v,
                typecode="8309" if st["enc"] else "8e00",
                mapper=os.path.basename(mapper) if mapper else None,
                pv=st["top"] if pv else None,
                devs=[st["base"]],
            )
            if p_t < p_cur:
                l_t = (p_t - off) // lsec * lsec if crypt else None
                t = l_t if crypt else p_t
                ops = []
                if pv:
                    self._in_use([pv["vg_uuid"]], "shrunk")
                    n_t = (t - pe_start) // ext
                    if alloc > n_t:
                        self.errors.append(
                            f"{v}: its logical volumes take {gib(alloc * ext)}, more than a {gib(p_t)} slice holds"
                        )
                        continue
                    ops += self._moves(v, st["top"], n_t)
                    if n_cur > n_t:
                        ops.append(
                            ("resize_pv", v, dict(vg=v, pv=st["top"], direction="shrink", size=t, devs=[st["top"]]))
                        )
                if crypt and l_cur > l_t:
                    ops.append(
                        (
                            "resize_luks",
                            v,
                            dict(
                                vg=v,
                                mapper=os.path.basename(mapper),
                                direction="shrink",
                                size=l_t // 512,
                                devs=[mapper],
                            ),
                        )
                    )
                part.update(direction="shrink", upper_bytes=off + t if crypt else (pe_start + n_t * ext if pv else 0))
                ops.append(("resize_partition", v, part))
                shrinks += ops
                continue
            ops = []
            p_av = p_cur
            if p_t > p_cur:
                part.update(direction="grow", upper_bytes=0)
                ops.append(("resize_partition", v, part))
                p_av = p_t
            top_av = p_av
            if crypt:
                l_av = (p_av - off) // lsec * lsec
                top_av = l_av
                if l_av - l_cur >= lsec:
                    ops.append(
                        (
                            "resize_luks",
                            v,
                            dict(vg=v, mapper=os.path.basename(mapper), direction="grow", size=None, devs=[mapper]),
                        )
                    )
            if pv and (top_av - pe_start) // ext > n_cur:
                ops.append(("resize_pv", v, dict(vg=v, pv=st["top"], direction="grow", size=None, devs=[st["top"]])))
            grows += ops
        for action, target, fields in resumes + shrinks + grows:
            self._act(action, target, **fields)

    def _moves(self, v, pv, n_t):
        segs = [
            (_int(s["pvseg_start"]), _int(s["pvseg_size"]), s.get("lv_name") or "")
            for s in self.o.segments
            if s.get("pv_name") == pv
        ]
        free = [[a, min(a + n, n_t)] for a, n, lv in sorted(segs) if not lv and a < n_t]
        moves = []
        for a, n, lv in sorted(segs):
            if not lv or a + n <= n_t:
                continue
            src = max(a, n_t)
            need = a + n - src
            dest = []
            while need and free:
                lo, hi = free[0]
                take = min(need, hi - lo)
                dest.append(f"{lo}-{lo + take - 1}")
                need -= take
                free[0][0] += take
                if free[0][0] >= hi:
                    free.pop(0)
            moves.append(
                ("pvmove", v, dict(vg=v, pv=pv, direction="shrink", source=f"{src}-{a + n - 1}", dest=dest, devs=[pv]))
            )
        return moves

    def _act(self, action, target, **fields):
        a = {"action": action, "target": target}
        a.update(fields)
        self.actions.append(a)

    def _ordered(self):
        def rank(a):
            if a["action"] in REMOVE_ORDER:
                return REMOVE_ORDER.index(a["action"])
            if a["action"] in RESIZE_ORDER:
                return len(REMOVE_ORDER)
            return len(REMOVE_ORDER) + 1 + CREATE_ORDER.index(a["action"])

        return sorted(self.actions, key=rank)


def vm_disks(xml):
    """Returns a domain XML's disks as (kind, target, source): volume /dev/<pool>/<volume> or block path; None if not XML."""
    out = []
    try:
        disks = list(ET.fromstring(xml).iter("disk")) if xml else []
    except ET.ParseError:
        return None
    for disk in disks:
        src, target = disk.find("source"), disk.find("target")
        name = target.get("dev") if target is not None else None
        if src is None:
            continue
        if disk.get("type") == "volume":
            out.append(("volume", name, f"/dev/{src.get('pool')}/{src.get('volume')}"))
        elif src.get("dev"):
            out.append(("block", name, src.get("dev")))
    return out


def storage_vm_probes(observed, declared):
    """Returns the commands, as [{key, argv}], that name each VM block disk's device as lsblk does."""
    probes = []
    for key, c in sorted((observed or {}).get("commands", {}).items()):
        if key.startswith("dumpxml:") and c.get("rc", 0) == 0:
            for kind, target, src in vm_disks(c.get("stdout")) or []:
                if kind == "block":
                    probes.append(
                        {
                            "key": f"vm-disk:{key.split(':', 1)[1]}:{target}",
                            "argv": ["lsblk", "--nodeps", "--noheadings", "--paths", "--output", "NAME", src],
                        }
                    )
    return probes


def storage_probes(observed, declared):
    """Returns the follow-up commands, as [{key, argv}], that the observation so far calls for."""
    cmds = (observed or {}).get("commands", {})
    probes = []
    devs = {}

    def walk(node):
        devs[node["name"]] = node
        for c in node.get("children") or []:
            walk(c)

    lsblk = cmds.get("lsblk", {})
    if lsblk.get("rc", 0) == 0 and lsblk.get("stdout", "").strip():
        try:
            nodes = json.loads(lsblk["stdout"]).get("blockdevices", [])
        except (ValueError, AttributeError):
            nodes = []
        for n in nodes:
            walk(n)
    for name, d in sorted(devs.items()):
        base = os.path.basename(name)
        if (d.get("type") or "").startswith("raid"):
            probes.append({"key": "mdadm-detail:" + base, "argv": ["mdadm", "--detail", "--export", "/dev/" + base]})
            probes.append({"key": "md-degraded:" + base, "argv": ["cat", f"/sys/block/{base}/md/degraded"]})
        if d.get("type") == "crypt":
            probes.append({"key": "crypt-status:" + base, "argv": ["cryptsetup", "status", base]})
        if reads_signatures(d.get("type")):
            probes.append({"key": "wipefs:" + base, "argv": ["wipefs", "--json", "--output", "TYPE,UUID", name]})
            found = cmds.get("wipefs:" + base, {})
            if found.get("rc", 0) == 0 and "crypto_LUKS" in {
                t for t, _ in wipefs_signatures(found.get("stdout")) or []
            }:
                probes.append({"key": "luks-dump:" + base, "argv": ["cryptsetup", "luksDump", "/dev/" + base]})
    domains = cmds.get("domains", {})
    if domains.get("rc", 0) == 0:
        for vm in sorted({l.strip() for l in domains.get("stdout", "").splitlines() if l.strip()}):
            probes.append({"key": "dumpxml:" + vm, "argv": ["virsh", "dumpxml", vm]})
    return probes


def systemd_escape_path(path):
    """Returns the systemd unit name stem for a path, as `systemd-escape --path` prints it."""
    out = []
    for i, ch in enumerate(path.strip("/")):
        if ch == "/":
            out.append("-")
        elif ch.isascii() and (ch.isalnum() or ch in ":_" or (ch == "." and i > 0)):
            out.append(ch)
        else:
            out.append(f"\\x{ord(ch):02x}")
    return "".join(out)


def storage_prepare(observed, declared):
    """Returns each LUKS volume on a declared device that the run keeps, and whether it is open."""
    o = Observation(observed, declared)
    if not hasattr(o, "luks"):
        return []
    storage = declared.get("storage") or {}
    arrays = storage.get("arrays") or {}
    found = []
    system_on = (storage.get("system") or {}).get("on")
    for v, spec in sorted((storage.get("volume_groups") or {}).items()):
        on = spec.get("on")
        bases = []
        if on in arrays and on == system_on:
            uuids = {e["uuid"] for e in o.arrays if e["suffix"] == v}
            bases = [n for n, m in o.md.items() if m["uuid"] in uuids]
        elif on in arrays:
            uuids = {e["uuid"] for e in o.arrays if e["suffix"] == on}
            bases = [n for n, m in o.md.items() if m["uuid"] in uuids]
        elif on in o.drives and o.drives[on]["dev"]:
            info = o.drives[on]
            if spec.get("size_gib") or on == (storage.get("system") or {}).get("on"):
                for p in (info["table"] or {}).get("parts", []):
                    if p["name"] == v:
                        bases += [
                            c
                            for c in o.children.get(info["dev"], [])
                            if (o.devs[c].get("partuuid") or "").lower() == p["uuid"]
                        ]
            else:
                bases = [info["dev"]]
        for b in bases:
            lk = o.luks.get(b)
            if not lk:
                continue
            if spec.get("encrypted") and lk["label"] == v:
                found.append(
                    {
                        "vg": v,
                        "device": b,
                        "uuid": lk["uuid"],
                        "label": lk["label"],
                        "open": any(o.devs[c]["type"] == "crypt" for c in o.children.get(b, [])),
                    }
                )
    return found


def storage_reprobe(observed, declared):
    """Returns the devices on the host file's drives for udev to probe again after a run; no logical volume is one."""
    o = Observation(observed, declared)
    return sorted(n for n in getattr(o, "devs", {}) if o.signed(n))


def storage_wiring(observed, declared):
    """Returns what the boot wiring needs from the observation after a run, and errors if the host still differs."""
    o = Observation(observed, declared)
    p = Planner(o, declared)
    result = p.plan()
    errors = list(result["errors"])
    if result["actions"]:
        errors.append(
            f"after the run, the plan still has actions: {', '.join(f'{a["action"]} {a["target"]}' for a in result['actions'])}"
        )
    w = {
        "errors": errors,
        "crypttab": [],
        "units": [],
        "mdadm": [],
        "luks": [],
        "arrays": False,
        "root_luks_uuid": None,
        "root_luks_device": None,
        "root_md_uuid": None,
        "omit_mdraid": False,
    }
    if errors:
        return w
    for st in p.stacks:
        v = st["vg"]
        if st["kind"] in ("array", "mirror"):
            md = o.md[st["base"]]
            w["arrays"] = True
            w["mdadm"].append(
                f"ARRAY /dev/md/{st['on'] if st['kind'] == 'array' else v} metadata=1.2 UUID={md['uuid']} name={md['name']}"
            )
        if st["enc"]:
            u = o.luks[st["base"]]["uuid"]
            w["luks"].append({"vg": v, "device": st["base"], "uuid": u})
            w["crypttab"].append(f"luks-{u} UUID={u} /etc/luks/{v}.key luks,nofail,x-systemd.device-timeout=90s")
            w["units"].append(f"systemd-cryptsetup@{systemd_escape_path('luks-' + u)}.service")
        elif st["kind"] == "slice":
            w["units"].append(systemd_escape_path("/dev/disk/by-partuuid/" + st["partuuid"]) + ".device")
        elif st["kind"] in ("array", "mirror"):
            w["units"].append(systemd_escape_path("/dev/disk/by-id/md-uuid-" + o.md[st["base"]]["uuid"]) + ".device")
        else:
            w["units"].append(systemd_escape_path("/dev/disk/by-id/" + st["on"]) + ".device")
    if p.root_luks:
        w["root_luks_device"] = p.root_luks
        w["root_luks_uuid"] = o.luks[p.root_luks]["uuid"]
    # The initramfs assembles a mirrored root's array, and only it (rd.md.uuid); else md stays out of it, so data
    # arrays assemble after the root under their names in /etc/mdadm.conf.
    if p.mirrored:
        w["arrays"] = True
        w["root_md_uuid"] = o.md[p.root_md]["uuid"]
    w["omit_mdraid"] = w["arrays"] and not p.mirrored
    return w


def storage_collect(results, observed=None):
    """Returns an observation from registered command results, each item carrying its key; adds to observed if given."""
    commands = dict((observed or {}).get("commands", {}))
    for r in results:
        commands[r["item"]["key"]] = {"rc": r.get("rc", 0), "stdout": r.get("stdout", "")}
    return {"commands": commands}


def storage_drive_commands(drives):
    """Returns the per-drive observation commands, as [{key, argv}], for by-id names."""
    out = []
    for d in drives:
        out.append({"key": "resolve:" + d, "argv": ["readlink", "-e", "/dev/disk/by-id/" + d]})
        out.append({"key": "sfdisk:" + d, "argv": ["sfdisk", "--json", "/dev/disk/by-id/" + d]})
        out.append({"key": "md-member:" + d, "argv": ["mdadm", "--examine", "--export", "/dev/disk/by-id/" + d]})
    return out


def storage_describe(action):
    """Returns one line saying what an action does, for the shown plan."""
    a = action
    extra = {
        "wipe_drive": lambda: f"holds {', '.join(a.get('holds') or []) or 'nothing'}",
        "create_partition": lambda: (
            f"partition {a['number']} on {a['drive']}, sectors {a['start']}-{a['end']}{', new GPT' if a.get('new_table') else ''}"
        ),
        "resize_partition": lambda: f"{a['direction']} to sector {a['end']}",
        "resize_luks": lambda: f"{a['direction']} to {f'{a["size"]} sectors' if a.get('size') else 'fill'}",
        "resize_pv": lambda: f"{a['direction']} to {f'{a["size"]} bytes' if a.get('size') else 'fill'}",
        "pvmove": lambda: f"extents {a['source']} to {', '.join(a['dest'])}",
        "format_luks": lambda: (
            f"on {a['device']}{'; replaces ' + ', '.join(a['replaces']) if a.get('replaces') else ''}"
        ),
        "create_vg": lambda: (
            f"on {a.get('device') or 'the LUKS volume on ' + a['base']}{'; replaces ' + ', '.join(a['replaces']) if a.get('replaces') else ''}"
        ),
    }.get(a["action"])
    return f"{a['action']} {a['target']}{f' ({extra()})' if extra else ''}"


ERASING = ("retire_pool", "remove_vg", "erase_luks", "stop_array", "delete_partition", "wipe_drive")


def storage_erases(actions):
    """Returns the line of each action that loses data: removing a pool, a volume group, LUKS, a partition or a drive's contents, or replacing them."""
    return [storage_describe(a) for a in actions or [] if a["action"] in ERASING or a.get("replaces")]


def storage_dump_safe(observed):
    """Returns the observation with each luksDump cut to its UUID, label and data segment, for a fixture."""
    keep = re.compile(
        r"\s*(LUKS header information|Version:|UUID:|Label:|Data segments:|\d+: crypt|offset:|length:|"
        r"cipher:|sector:)"
    )
    out = {"commands": {}}
    for key, c in (observed or {}).get("commands", {}).items():
        if key.startswith("luks-dump:"):
            head = (c.get("stdout") or "").split("\nKeyslots:", 1)[0]
            c = dict(c, stdout="".join(l + "\n" for l in head.splitlines() if keep.match(l)))
        out["commands"][key] = c
    return out


def storage_preflight(tree, ident, protected, below=(), mounts=True):
    """Returns why a device can't be destroyed, from lsblk's tree (--list) and own row (--nodeps) for its path."""
    rows = json.loads(tree).get("blockdevices") or []
    me = (json.loads(ident).get("blockdevices") or [{}])[0]
    first = rows[0] if rows else {}
    if not me.get("maj:min") or first.get("maj:min") != me.get("maj:min"):
        return [
            f"lsblk lists {first.get('name')} ({first.get('maj:min')}) first, not {me.get('name')} ({me.get('maj:min')})"
        ]
    problems = []
    for i, r in enumerate(rows):
        if r["name"] in protected:
            problems.append(f"{r['name']} is protected")
        on = [m for m in r.get("mountpoints") or [] if m]
        if mounts and on:
            problems.append(f"{r['name']} is mounted at {', '.join(on)}")
        if i and r.get("type") not in below:
            problems.append(f"{r['name']} ({r.get('type')}) is open on it")
    return problems


def storage_plan(observed, declared):
    """Returns {errors, actions, notes} for a host."""
    return Planner(Observation(observed, declared), declared).plan()


class FilterModule:
    """The storage role's filters."""

    def filters(self):
        return {
            "storage_plan": storage_plan,
            "storage_probes": storage_probes,
            "storage_prepare": storage_prepare,
            "storage_wiring": storage_wiring,
            "storage_collect": storage_collect,
            "storage_drive_commands": storage_drive_commands,
            "storage_describe": storage_describe,
            "storage_erases": storage_erases,
            "storage_preflight": storage_preflight,
            "storage_vm_probes": storage_vm_probes,
            "storage_dump_safe": storage_dump_safe,
            "storage_reprobe": storage_reprobe,
        }


def main(argv):
    if argv[1:] == ["--keys"]:
        print("\n".join(KEYS))
        return 0
    if argv[1:2] == ["--collect"] and len(argv) == 3:
        with open(argv[2]) as f:
            print(json.dumps(storage_collect(json.load(f)), indent=1))
        return 0
    if argv[1:2] == ["--dump-safe"] and len(argv) == 3:
        with open(argv[2]) as f:
            print(json.dumps(storage_dump_safe(json.load(f)), indent=1))
        return 0
    if argv[1:2] == ["--preflight"] and len(argv) == 3:
        with open(argv[2]) as f:
            a = json.load(f)
        print(json.dumps(storage_preflight(a["tree"], a["ident"], a["protected"], a["below"], a["mounts"])))
        return 0
    if argv[1:2] == ["--guard"] and len(argv) == 5:
        with open(argv[2]) as f, open(argv[3]) as g, open(argv[4]) as h:
            observed, declared, plan = json.load(f), json.load(g), json.load(h)
        p = Planner(Observation(observed, declared), declared)
        if not p.errors:
            p._declaration()
            p._protect()
        if not p.errors:
            p.guard(plan.get("actions", []))
        print(json.dumps({"errors": p.errors}, indent=1))
        return 0
    fn = storage_plan
    modes = {
        "--probes": storage_probes,
        "--vm-probes": storage_vm_probes,
        "--prepare": storage_prepare,
        "--wiring": storage_wiring,
        "--reprobe": storage_reprobe,
    }
    if argv[1:2] and argv[1] in modes:
        fn = modes[argv[1]]
        argv = argv[1:]
    if len(argv) != 3:
        print(
            "usage: storage_plan.py [--probes|--vm-probes|--prepare|--wiring|--reprobe] observed.json declared.json | --guard observed.json "
            "declared.json plan.json | --preflight args.json | --dump-safe observed.json | --collect results.json | --keys",
            file=sys.stderr,
        )
        return 2
    with open(argv[1]) as f:
        observed = json.load(f)
    with open(argv[2]) as f:
        declared = json.load(f)
    print(json.dumps(fn(observed, declared), indent=1))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))

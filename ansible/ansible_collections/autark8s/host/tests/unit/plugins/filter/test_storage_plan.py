# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

"""Unit tests of the storage role's filters: the planner that decides what to create, wipe or refuse on a host."""

import copy
import json
import os
import re
import shlex
import subprocess
import uuid as uuidlib

import pytest

from ansible_collections.autark8s.host.plugins.filter.storage_plan import (
    main,
    storage_collect,
    storage_describe,
    storage_drive_commands,
    storage_dump_safe,
    storage_erases,
    storage_plan,
    storage_preflight,
    storage_prepare,
    storage_probes,
    storage_reprobe,
    storage_vm_probes,
    storage_wiring,
    systemd_escape_path,
)

GIB = 2**30
MIB = 2**20
EXTENT = 4 * MIB
BIOS = "21686148-6449-6E6F-744E-656564454649"
ESP = "C12A7328-F81F-11D2-BA4B-00A0C93EC93B"
LINUX = "0FC63DAF-8483-4772-8E79-3D69D8477DE4"
T_LUKS = "CA7D7CCB-63ED-4C53-861C-1742536059CC"
T_LVM = "E6D6D379-F507-44C2-A23C-238F2A3DF928"
T_RAID = "A19D880F-05FC-4D3B-A006-743F0F84911E"
A, B, C, D = "nvme-A", "nvme-B", "ata-C", "ata-D"
DEV_A, DEV_B, DEV_C, DEV_D = "/dev/nvme0n1", "/dev/nvme1n1", "/dev/sda", "/dev/sdb"
H1, H2 = "ata-H1", "ata-H2"
ROOT_LUKS = "c0000000-0000-4000-8000-000000000003"
VMS_LUKS = "c0000000-0000-4000-8000-000000000004"
DATA_LUKS = "c0000000-0000-4000-8000-00000000000b"
REINSTALL = "Changing it is a reinstall."
NS = uuidlib.UUID("00000000-0000-4000-8000-000000000000")


def uid(*parts):
    return str(uuidlib.uuid5(NS, ":".join(str(p) for p in parts)))


def lvm_uid(*parts):
    h = uuidlib.uuid5(NS, ":".join(str(p) for p in parts)).hex
    return "-".join([h[:6], h[6:10], h[10:14], h[14:18], h[18:22], h[22:26], h[26:32]])


def md_uid(*parts):
    h = uuidlib.uuid5(NS, ":".join(str(p) for p in parts)).hex
    return ":".join([h[0:8], h[8:16], h[16:24], h[24:32]])


def pnode(dev, n):
    return f"{dev}{'p' if dev[-1].isdigit() else ''}{n}"


class Render:
    """Renders a host described compactly (drives, partitions, what sits on each, arrays, mounts, VMs) as raw outputs."""

    def __init__(self, sc):
        self.sc = sc
        self.blk, self.order, self.kids, self.mounts = {}, [], {}, []
        self.pvs, self.lvs, self.vgs, self.segs, self.alias = [], [], {}, [], {}
        self.luks, self.crypt, self.md_members, self.member_sb, self.member_fs = {}, {}, {}, {}, {}
        self.drive_devs, self.tables, self.out = {}, {}, {}

    def node(self, name, typ, size, parent=None, **kw):
        if name not in self.blk:
            sector = self.blk[parent]["log-sec"] if parent else kw.pop("sector", 512)
            self.blk[name] = dict(name=name, type=typ, size=size, pkname=parent, start=None, mountpoints=[None])
            self.blk[name].update({"log-sec": sector, "fstype": None, "uuid": None}, **kw)
            self.order.append(name)
        if parent:
            self.kids.setdefault(parent, [])
            if name not in self.kids[parent]:
                self.kids[parent].append(name)

    def content(self, dev, size, c, where):
        if not c:
            return
        b = self.blk[dev]
        if "fs" in c:
            b["fstype"], b["uuid"] = c["fs"], c.get("uuid", uid(where, "fs"))
            if c.get("mount"):
                b["mountpoints"] = [c["mount"]]
                self.mounts.append((c["mount"], dev, c["fs"]))
        elif "luks" in c:
            lk = c["luks"]
            u = lk.get("uuid", uid(where, "luks"))
            b["fstype"], b["uuid"] = "crypto_LUKS", u
            offset, sector = lk.get("offset", 16 * MIB), lk.get("sector", 4096)
            self.luks[dev] = dict(uuid=u, label=lk.get("label"), offset=offset, sector=sector)
            if lk.get("open", True):
                name = lk.get("mapper", "luks-" + u)
                msize = lk.get("size", size - offset)
                self.node("/dev/mapper/" + name, "crypt", msize, dev, **{"log-sec": sector})
                self.crypt[name] = dict(device=lk.get("status_device", dev), offset=offset // 512, size=msize // 512)
                self.crypt[name]["sector"] = sector
                self.content("/dev/mapper/" + name, msize, lk.get("content"), where + ":luks")
        elif "pv" in c:
            self.pv(dev, size, c["pv"], where)
        elif "md" in c:
            b["fstype"], b["uuid"] = "linux_raid_member", uid(c["md"], "member")
            self.md_members.setdefault(c["md"], []).append(dev)

    def pv(self, dev, size, p, where):
        vg = p.get("vg", "")
        vg_uuid = p.get("vg_uuid", lvm_uid(vg, "vg") if vg else "")
        pe_start, dev_size = p.get("pe_start", MIB), p.get("dev_size", size)
        count = p.get("pe_count", (dev_size - pe_start) // EXTENT)
        self.blk[dev]["fstype"], self.blk[dev]["uuid"] = "LVM2_member", p.get("pv_uuid", lvm_uid(where, "pv"))
        used, pos, segs = 0, 0, []
        for lv in p.get("lvs", []):
            ranges = lv.get("segments") or [[pos, lv["extents"]]]
            for start, n in ranges:
                segs.append((start, n, lv["name"]))
                used += n
                pos = max(pos, start + n)
            dm = f"/dev/mapper/{vg.replace('-', '--')}-{lv['name'].strip('[]').replace('-', '--')}"
            seen = any(x["lv_name"] == lv["name"] and x["vg_uuid"] == vg_uuid for x in self.lvs)
            if not lv["name"].startswith("["):
                self.alias[f"/dev/{vg}/{lv['name']}"] = dm
                self.node(dm, "lvm", sum(n for _, n in ranges) * EXTENT, dev, fstype=lv.get("fs"))
                if lv.get("mount") and not seen:
                    self.blk[dm]["mountpoints"] = [lv["mount"]]
                    self.mounts.append((lv["mount"], dm, lv.get("fs", "xfs")))
            if seen:
                continue
            attr = lv.get("attr") or f"-wi-a{'o' if lv.get('open') else '-'}----"
            path = "" if lv["name"].startswith("[") else f"/dev/{vg}/{lv['name']}"
            self.lvs.append(dict(lv_name=lv["name"], vg_name=vg, vg_uuid=vg_uuid, lv_path=path, lv_dm_path=dm))
            self.lvs[-1].update(lv_attr=attr, lv_size=str(sum(n for _, n in ranges) * EXTENT))
        cur, free = 0, []
        for start, n, _ in sorted(segs):
            if start > cur:
                free.append((cur, start - cur, ""))
            cur = max(cur, start + n)
        if cur < count:
            free.append((cur, count - cur, ""))
        for start, n, name in sorted(segs + free):
            self.segs.append(
                dict(pv_name=dev, vg_uuid=vg_uuid, pvseg_start=str(start), pvseg_size=str(n), lv_name=name)
            )
        self.pvs.append(
            dict(
                pv_name=dev,
                vg_name=vg,
                pv_uuid=self.blk[dev]["uuid"],
                vg_uuid=vg_uuid,
                dev_size=str(dev_size),
                pv_size=str(count * EXTENT),
                pe_start=str(pe_start),
                pv_pe_count=str(count),
                pv_pe_alloc_count=str(used),
                _listed=p.get("in_devices_file", True),
            )
        )
        if vg:
            self.vgs.setdefault(vg_uuid, dict(vg_name=vg, vg_uuid=vg_uuid, vg_extent_size=str(EXTENT), pv_count=0))
            self.vgs[vg_uuid]["pv_count"] += 1

    def drives(self):
        for key in ("drives", "unlisted"):
            for did, d in self.sc.get(key, {}).items():
                dev, sector, size = d["dev"], d.get("sector", 512), d["size"]
                if key == "drives":
                    self.drive_devs[did] = dev
                self.node(dev, "disk", size, sector=sector)
                parts = d.get("partitions", [])
                for p in parts:
                    p.setdefault("uuid", uid(did, p["n"], "part"))
                    if p.get("kernel_missing"):
                        continue
                    start = p.get("kernel_start", p["start"]) * sector // 512
                    self.node(pnode(dev, p["n"]), "part", p.get("kernel_size", p["size"] * sector), dev, start=start)
                    self.content(pnode(dev, p["n"]), p["size"] * sector, p.get("content"), f"{did}:{p['n']}")
                self.content(dev, size, d.get("content"), did)
                self.out["resolve:" + did] = dict(rc=0, stdout=dev + "\n")
                table = self.tables[dev] = d.get("table", "gpt" if parts else None)
                if not table:
                    self.out["sfdisk:" + did] = dict(rc=1, stdout="")
                    continue
                pt = dict(label=table, device=dev, unit="sectors", sectorsize=sector, partitions=[])
                if table == "gpt":
                    pt.update(firstlba=d.get("firstlba", 2048), lastlba=size // sector - (34 if sector == 512 else 6))
                for p in parts:
                    if p.get("disk_missing"):
                        continue
                    e = dict(node=pnode(dev, p["n"]), start=p["start"], size=p.get("disk_size", p["size"]))
                    e.update(type=p.get("type", T_LVM), uuid=p["uuid"].upper())
                    if p.get("name"):
                        e["name"] = p["name"]
                    pt["partitions"].append(e)
                self.out["sfdisk:" + did] = dict(rc=0, stdout=json.dumps({"partitiontable": pt}))

    def arrays(self):
        lines = []
        for key, a in self.sc.get("arrays", {}).items():
            members = self.md_members.get(key, [])
            mu, name, meta = a.get("uuid", md_uid(key, "md")), a.get("name", "host:" + key), a.get("metadata", "1.2")
            listed = a.get("superblock_members", members)
            for m in members:
                self.member_sb[m] = (mu, name)
                if meta == "1.0" and "fs" in (a.get("content") or {}):
                    self.member_fs[m] = (a["content"]["fs"], a["content"].get("uuid", uid("md:" + key, "fs")))
            named = f" name={name}" if a.get("examine_name", True) else ""
            lines.append(
                f"ARRAY /dev/md/{name.split(':')[-1]}  level=raid1 metadata={meta} num-devices={len(listed)} "
                f"UUID={mu}{named}\n   devices={','.join(listed)}"
            )
            dev = a.get("dev")
            if not dev:
                continue
            inside = [m for m in members if m not in a.get("removed", [])]
            size = a.get("size", min(self.blk[m]["size"] for m in members) - 128 * MIB)
            for m in inside:
                self.node(dev, a.get("level", "raid1"), size, m)
            exp = [f"MD_LEVEL={a.get('level', 'raid1')}", f"MD_DEVICES={len(members)}", f"MD_METADATA={meta}"]
            exp += [f"MD_UUID={mu}", f"MD_DEVNAME={name.split(':')[-1]}", f"MD_NAME={name}"]
            for i, m in enumerate(inside):
                tag = m.replace("/", "_")[1:]
                role = "spare" if m in a.get("rebuilding", []) else str(i)
                exp += [f"MD_DEVICE_{tag}_ROLE={role}", f"MD_DEVICE_{tag}_DEV={a.get('detail_paths', {}).get(m, m)}"]
            self.out["mdadm-detail:" + os.path.basename(dev)] = dict(rc=0, stdout="\n".join(exp) + "\n")
            self.out["md-degraded:" + os.path.basename(dev)] = dict(rc=0, stdout=f"{a.get('degraded', 0)}\n")
            self.content(dev, size, a.get("content"), "md:" + key)
        self.out["mdadm-examine"] = dict(rc=0, stdout="".join(line + "\n" for line in lines))

    def probes(self):
        for did, dev in self.drive_devs.items():
            if dev in self.member_sb:
                mu, name = self.member_sb[dev]
                self.out["md-member:" + did] = dict(rc=0, stdout=f"MD_LEVEL=raid1\nMD_NAME={name}\nMD_UUID={mu}\n")
            else:
                self.out["md-member:" + did] = dict(rc=1, stdout="")
        for name, b in self.blk.items():
            if b["type"] not in ("disk", "part", "crypt") and not b["type"].startswith("raid"):
                continue
            table = self.tables.get(name) if b["type"] == "disk" else None
            signs = [dict(type=t, uuid=None) for t in {"gpt": ["gpt", "gpt", "PMBR"], "dos": ["dos"]}.get(table, [])]
            if b["fstype"]:
                signs.append(dict(type=b["fstype"], uuid=b["uuid"]))
            if name in self.member_fs:
                signs.append(dict(type=self.member_fs[name][0], uuid=self.member_fs[name][1]))
            self.out["wipefs:" + os.path.basename(name)] = dict(rc=0, stdout=json.dumps({"signatures": signs}))

    def tree(self, name):
        n = {k: v for k, v in self.blk[name].items() if k not in ("fstype", "uuid")}
        if self.kids.get(name):
            n["children"] = [self.tree(k) for k in self.kids[name]]
        return n

    def lvm(self, kind, rows):
        return dict(rc=0, stdout=json.dumps({"report": [{kind: rows}]}))

    def run(self):
        self.drives()
        self.arrays()
        self.probes()
        roots = [n for n in self.order if self.blk[n]["type"] == "disk"]
        self.out["lsblk"] = dict(rc=0, stdout=json.dumps({"blockdevices": [self.tree(r) for r in roots]}))
        fs = [dict(target=t, source=s, fstype=f) for t, s, f in sorted(self.mounts)]
        top = [dict(f, children=[x for x in fs if x["target"] != "/"]) for f in fs if f["target"] == "/"]
        self.out["findmnt"] = dict(rc=0, stdout=json.dumps({"filesystems": top or fs}))
        fstab = self.sc.get("fstab")
        if fstab is None:
            fstab = [
                dict(target=t, source=s if s.startswith("/dev/mapper/") else "UUID=" + self.blk[s]["uuid"])
                for t, s, _ in sorted(self.mounts)
            ]
        self.out["fstab"] = dict(rc=0, stdout=json.dumps({"filesystems": fstab}))
        self.out["crypttab"] = dict(rc=0, stdout=self.sc.get("crypttab", ""))
        rows = [{k: v for k, v in p.items() if k != "_listed"} for p in self.pvs]
        self.out["pvs"] = self.lvm("pv", [r for r, p in zip(rows, self.pvs, strict=True) if p["_listed"]])
        self.out["pvs-all"] = self.lvm("pv", rows)
        self.out["vgs"] = self.lvm("vg", [dict(v, pv_count=str(v["pv_count"])) for v in self.vgs.values()])
        self.out["lvs"] = self.lvm("lv", self.lvs)
        self.out["pvs-segments"] = self.lvm("pvseg", self.segs)
        for dev, lk in self.luks.items():
            self.out["luks-dump:" + os.path.basename(dev)] = dict(
                rc=0,
                stdout=f"LUKS header information\nVersion:       \t2\nUUID:          \t{lk['uuid']}\n"
                f"Label:         \t{lk['label'] or '(no label)'}\n\nData segments:\n  0: crypt\n"
                f"\toffset: {lk['offset']} [bytes]\n\tlength: (whole device)\n\tsector: {lk['sector']} [bytes]\n\n"
                "Keyslots:\n  0: luks2\n\tKey:        512 bits\n",
            )
        for name, c in self.crypt.items():
            self.out["crypt-status:" + name] = dict(
                rc=0,
                stdout=f"/dev/mapper/{name} is active and is in use.\n  type:    LUKS2\n  device:  {c['device']}\n"
                f"  sector size:  {c['sector']}\n  offset:  {c['offset']} sectors\n  size:    {c['size']} sectors\n",
            )
        doms = self.sc.get("domains")
        self.out["domains"] = (
            dict(rc=127, stdout="") if doms is None else dict(rc=0, stdout="".join(d + "\n" for d in doms))
        )
        for vm, disks in (doms or {}).items():
            xml = [f"<domain type='kvm'><name>{vm}</name><devices>"]
            for i, disk in enumerate(disks):
                target = "vd" + chr(ord("a") + i)
                if "pool" in disk:
                    xml.append(f"<disk type='volume'><source pool='{disk['pool']}' volume='{disk['volume']}'/>")
                else:
                    xml.append(f"<disk type='block'><source dev='{disk['dev']}'/>")
                    name = disk.get(
                        "resolves_to", self.alias.get(disk["dev"], disk["dev"] if disk["dev"] in self.blk else None)
                    )
                    self.out[f"vm-disk:{vm}:{target}"] = (
                        dict(rc=0, stdout=name + "\n") if name else dict(rc=32, stdout="")
                    )
                xml.append(f"<target dev='{target}' bus='virtio'/></disk>")
            self.out["dumpxml:" + vm] = dict(rc=0, stdout="".join(xml) + "</devices></domain>\n")
        for k, v in self.sc.get("override", {}).items():
            if v is None:
                self.out.pop(k, None)
            else:
                self.out[k] = v
        return {"commands": self.out}


def render(sc):
    return Render(copy.deepcopy(sc)).run()


# The hosts: what each scenario starts from.


def system_parts(dev_uuid_base="a0000000-0000-4000-8000-00000000000"):
    """A system drive as the install leaves it: BIOS boot, /boot of 1 GiB, and an encrypted root of 40 GiB."""
    return [
        {"n": 1, "start": 2048, "size": 2048, "type": BIOS, "uuid": dev_uuid_base + "1"},
        {
            "n": 2,
            "start": 4096,
            "size": 2097152,
            "type": LINUX,
            "uuid": dev_uuid_base + "2",
            "content": {"fs": "ext4", "mount": "/boot", "uuid": "b0000000-0000-4000-8000-000000000002"},
        },
        {
            "n": 3,
            "start": 2101248,
            "size": 83886080,
            "type": LINUX,
            "uuid": dev_uuid_base + "3",
            "content": {"luks": {"uuid": ROOT_LUKS, "label": None, "content": {"pv": root_pv()}}},
        },
    ]


def root_pv():
    return {"vg": "system", "lvs": [{"name": "root", "extents": 10235, "open": True, "fs": "xfs", "mount": "/"}]}


def host():
    """A host fresh from the install: the system on A, B blank, libvirt with no VMs."""
    return {
        "drives": {
            A: {"dev": DEV_A, "size": 512 * GIB, "partitions": system_parts()},
            B: {"dev": DEV_B, "size": 512 * GIB},
        },
        "crypttab": f"luks-{ROOT_LUKS} UUID={ROOT_LUKS} none luks\n",
        "domains": {},
    }


def vms_part(size=100 * GIB // 512, **content):
    luks = {"uuid": VMS_LUKS, "label": "vms", "content": {"pv": {"vg": "vms", "lvs": []}}}
    luks.update(content)
    return {"n": 4, "start": 85987328, "size": size, "type": T_LUKS, "name": "vms", "content": {"luks": luks}}


def built():
    """host() with its storage built: vms a slice of A, data the whole of B, both encrypted."""
    sc = host()
    sc["drives"][A]["partitions"].append(vms_part())
    sc["drives"][B]["content"] = data_luks()
    return sc


def data_luks(**luks):
    lk = {"uuid": DATA_LUKS, "label": "data", "content": {"pv": {"vg": "data", "lvs": []}}}
    lk.update(luks)
    return {"luks": lk}


def declared(*vgs, **changes):
    """The host file of host(): vms 100 GiB on A and data on B, both encrypted, unless volume groups are given."""
    d = {
        "storage": {
            "system": {"on": A, "boot_gib": 1, "root_gib": 40, "encrypted": True, "fs": "xfs"},
            "volume_groups": dict(vgs)
            if vgs
            else {"vms": {"on": A, "size_gib": 100, "encrypted": True}, "data": {"on": B, "encrypted": True}},
        },
        "hardware_drives": [A, B],
        "has_passphrase": True,
        "check_mode": False,
    }
    d.update(changes)
    return d


def hdd_host(sc=None):
    """A host with an hdd array of the whole drives C and D beside A and B."""
    sc = sc or host()
    sc["drives"][C] = {"dev": DEV_C, "size": 1024 * GIB}
    sc["drives"][D] = {"dev": DEV_D, "size": 1024 * GIB}
    return sc


def hdd_built(sc=None):
    sc = hdd_host(sc)
    sc["drives"][C]["content"] = sc["drives"][D]["content"] = {"md": "hdd"}
    sc["arrays"] = {"hdd": {"dev": "/dev/md127", "content": data_luks(label="hdd", uuid=HDD_LUKS)}}
    sc["arrays"]["hdd"]["content"]["luks"]["content"] = {"pv": {"vg": "hdd", "lvs": []}}
    return sc


HDD_LUKS = "d0000000-0000-4000-8000-0000000000a0"


def hdd_declared(**vgs):
    d = declared(("hdd", {"on": "hdd", "encrypted": True}), *vgs.items())
    d["storage"]["arrays"] = {"hdd": {"raid": 1, "drives": [C, D]}}
    d["hardware_drives"] = [A, B, C, D]
    return d


def mirror_parts(i):
    """A drive of a mirrored system as the install leaves it: ESP, /boot and the root, each a member of an array."""
    u = f"e0000000-0000-4000-8000-0000000000{i}"
    return [
        {"n": 1, "start": 4096, "size": 524288, "type": ESP, "uuid": u + "1", "content": {"md": "0"}},
        {"n": 2, "start": 528384, "size": 2097152, "type": T_RAID, "uuid": u + "2", "content": {"md": "1"}},
        {"n": 3, "start": 2625536, "size": 83886080, "type": T_RAID, "uuid": u + "3", "content": {"md": "2"}},
        {"n": 4, "start": 2048, "size": 2048, "type": BIOS, "uuid": u + "4"},
    ]


MIRROR_ROOT_LUKS = "e0000000-0000-4000-8000-0000000000cc"


def mirrored():
    """A host with its system on a mirror of H1 and H2, as the install leaves it."""
    luks = {
        "uuid": MIRROR_ROOT_LUKS,
        "label": None,
        "content": {"pv": dict(root_pv(), lvs=[dict(root_pv()["lvs"][0], extents=10227)])},
    }
    return {
        "drives": {
            H1: {"dev": DEV_C, "size": 1024 * GIB, "firstlba": 34, "partitions": mirror_parts(1)},
            H2: {"dev": DEV_D, "size": 1024 * GIB, "firstlba": 34, "partitions": mirror_parts(2)},
        },
        "arrays": {
            "0": {
                "name": "rescue:0",
                "dev": "/dev/md0",
                "metadata": "1.0",
                "size": 268369920,
                "content": {"fs": "vfat", "mount": "/boot/efi", "uuid": "EE00-0001"},
            },
            "1": {
                "name": "rescue:1",
                "dev": "/dev/md1",
                "size": 1071644672,
                "content": {"fs": "ext4", "mount": "/boot", "uuid": "e0000000-0000-4000-8000-0000000000bb"},
            },
            "2": {"name": "rescue:2", "dev": "/dev/md2", "size": 42915069952, "content": {"luks": luks}},
        },
        "crypttab": f"luks-{MIRROR_ROOT_LUKS} UUID={MIRROR_ROOT_LUKS} none luks\n",
        "domains": {},
    }


def mirror_declared(*vgs, **changes):
    """The host file of mirrored(): vms 20 GiB on the system array, encrypted, unless volume groups are given."""
    d = {
        "storage": {
            "arrays": {"system": {"raid": 1, "drives": [H1, H2]}},
            "system": {"on": "system", "boot_gib": 1, "root_gib": 40, "encrypted": True, "fs": "xfs"},
            "volume_groups": dict(vgs) if vgs else {"vms": {"on": "system", "size_gib": 20, "encrypted": True}},
        },
        "hardware_drives": [H1, H2],
        "has_passphrase": True,
        "check_mode": False,
    }
    d.update(changes)
    return d


VMS_MD = "e0000000:00004000:80000000:000000a5"


def mirror_built(size=20 * GIB // 512):
    """mirrored() with vms built: a partition named vms on each drive, an array of them, LUKS and a volume group."""
    sc = mirrored()
    start = 86511616
    for did in (H1, H2):
        sc["drives"][did]["partitions"].append(
            {"n": 5, "start": start, "size": size, "type": T_RAID, "name": "vms", "content": {"md": "vms"}}
        )
    luks = {"uuid": VMS_LUKS, "label": "vms", "content": {"pv": {"vg": "vms", "lvs": []}}}
    sc["arrays"]["vms"] = {"dev": "/dev/md127", "uuid": VMS_MD, "content": {"luks": luks}}
    return sc


def breaches(observation, result):
    """Each way the plan touches the protected set, worked out from the raw outputs alone, never by asking the planner.

    The protected set: the chain under /, /boot, every BIOS boot and EFI partition on every disk under / and what sits
    on them, every PV of the root's volume group, and for each md array among them, the partitions its superblock
    names. No action may name one, re-create a system drive's table or name a protected partition by number."""
    cmds = observation["commands"]
    if not result.get("actions"):
        return []
    nodes, parents = {}, {}

    def walk(n, parent):
        nodes[n["name"]] = dict(n)
        parents.setdefault(n["name"], set())
        if parent:
            parents[n["name"]].add(parent)
        for c in n.get("children") or []:
            walk(c, n["name"])

    def report(key):
        return json.loads(cmds[key]["stdout"])["report"][0].popitem()[1]

    for n in json.loads(cmds["lsblk"]["stdout"])["blockdevices"]:
        walk(n, None)
    for k, c in cmds.items():
        disk = (
            (cmds.get("resolve:" + k.split(":", 1)[1], {}).get("stdout") or "").strip()
            if k.startswith("sfdisk:")
            else ""
        )
        if not disk or c.get("rc", 0) != 0:
            continue
        by_n = {
            int(re.search(r"(\d+)$", p["node"]).group(1)): p["uuid"]
            for p in json.loads(c["stdout"])["partitiontable"].get("partitions", [])
        }
        for n in [n for n in nodes if nodes[n]["type"] == "part" and disk in parents[n]]:
            nodes[n]["partn"] = int(re.search(r"(\d+)$", n).group(1))
            nodes[n]["partuuid"] = (by_n.get(nodes[n]["partn"]) or "").lower()
    for n in nodes:
        c = cmds.get("wipefs:" + n.rsplit("/", 1)[-1], {})
        if c.get("rc", 0) == 0 and (c.get("stdout") or "").strip():
            nodes[n]["uuids"] = {(x.get("uuid") or "").lower() for x in json.loads(c["stdout"])["signatures"]} - {""}

    def closure(name, edges):
        seen, todo = {name}, [name]
        while todo:
            for p in edges.get(todo.pop(), ()):
                if p not in seen:
                    seen.add(p)
                    todo.append(p)
        return seen

    kids = {}
    for n, ps in parents.items():
        for p in ps:
            kids.setdefault(p, set()).add(n)

    def up(name):
        return closure(name, parents)

    def down(name):
        return closure(name, kids)

    def flat(fs):
        for f in fs:
            yield f
            yield from flat(f.get("children") or [])

    def resolve(s):
        m = re.match(r"/dev/disk/by-(id|partuuid|uuid)/(.+)$", s)
        if not m:
            return s
        if m.group(1) == "id":
            return (cmds.get("resolve:" + m.group(2), {}).get("stdout") or "").strip() or s
        want = m.group(2).lower()
        key = "partuuid" if m.group(1) == "partuuid" else "uuids"
        found = [
            n for n in nodes if (nodes[n].get(key) == want if key == "partuuid" else want in nodes[n].get(key, ()))
        ]
        return found[0] if len(found) == 1 else s

    mounts = {
        f["target"]: re.sub(r"\[.*\]$", "", f["source"])
        for f in flat(json.loads(cmds["findmnt"]["stdout"])["filesystems"])
    }
    if "/" not in mounts:
        return []
    chain = up(mounts["/"])
    disks = {n for n in chain if nodes[n]["type"] == "disk"}
    root_lv = [lv for lv in report("lvs") if mounts["/"] in (lv.get("lv_dm_path"), lv.get("lv_path"))]
    vg_uuid = root_lv[0]["vg_uuid"] if root_lv else None
    vg_name = root_lv[0]["vg_name"] if root_lv else None
    names = set(chain) - disks
    if "/boot" in mounts:
        names |= up(mounts["/boot"]) - disks
    for pv in report("pvs-all"):
        if vg_uuid and pv.get("vg_uuid") == vg_uuid:
            names |= up(pv["pv_name"]) - disks
    sys_ids = [
        k.split(":", 1)[1]
        for k, c in cmds.items()
        if k.startswith("resolve:") and (c.get("stdout") or "").strip() in disks
    ]
    boot_parts = set()
    for sid in sys_ids:
        for p in json.loads(cmds["sfdisk:" + sid]["stdout"])["partitiontable"].get("partitions", []):
            if (p.get("type") or "").upper() in (BIOS, ESP):
                boot_parts.add(p["uuid"].lower())
    for n in [n for n in nodes if (nodes[n].get("partuuid") or "") in boot_parts]:
        names |= down(n)
    md_uuids = set()
    for n in [n for n in names if nodes[n]["type"].startswith("raid")]:
        detail = cmds.get("mdadm-detail:" + n.rsplit("/", 1)[-1], {}).get("stdout") or ""
        md_uuids |= {m.group(1).lower() for m in re.finditer(r"(?m)^MD_UUID=(\S+)$", detail)}
    for block in re.split(r"(?m)^(?=ARRAY)", cmds["mdadm-examine"].get("stdout") or ""):
        u, d = re.search(r"UUID=(\S+)", block), re.search(r"devices=(\S+)", block)
        if u and d and u.group(1).lower() in md_uuids:
            names |= {resolve(x) for x in d.group(1).split(",") if resolve(x) in nodes}
    partuuids = {(nodes[n].get("partuuid") or "").lower() for n in names} - {""}
    numbers = {d: {nodes[n].get("partn") for n in names if nodes[n]["type"] == "part" and d in up(n)} for d in disks}
    forbidden = {s.lower() for s in names | partuuids | disks | md_uuids | {vg_uuid, vg_name} - {None}}
    forbidden |= {"/dev/disk/by-id/md-uuid-" + u for u in md_uuids}
    forbidden |= {s.lower() for sid in sys_ids for s in (sid, "/dev/disk/by-id/" + sid)}
    protected = {n.lower() for n in names} | {d.lower() for d in disks}

    def strings(v):
        if isinstance(v, str):
            yield v
        elif isinstance(v, dict):
            for x in v.values():
                yield from strings(x)
        elif isinstance(v, list):
            for x in v:
                yield from strings(x)

    bad = []
    for a in result["actions"]:
        rest = {k: v for k, v in a.items() if k not in ("drive", "drive_dev")}
        if a.get("mapper"):
            rest["_mapper"] = "/dev/mapper/" + a["mapper"]
        found = set(strings(rest))
        hits = sorted({s for s in found if s.lower() in forbidden})
        hits += sorted(
            s for s in found - set(hits) if resolve(s) in nodes and {n.lower() for n in down(resolve(s))} & protected
        )
        if hits:
            bad.append(f"{a['action']} {a.get('target')} names {', '.join(hits)}")
        on = {resolve("/dev/disk/by-id/" + a["drive"]) if a.get("drive") else None, a.get("drive_dev")} & disks
        if on and (a.get("new_table") or a["action"] == "wipe_drive"):
            bad.append(f"{a['action']} {a.get('target')} re-creates or wipes the system drive's table")
        if any(a.get("number") in numbers[d] for d in on):
            bad.append(
                f"{a['action']} {a.get('target')} names the protected partition {a['number']} of the system drive"
            )
    return bad


def off_drives(observation, decl, result):
    """Each action that reaches a device not wholly on the host file's drives, worked out from the raw outputs alone."""
    cmds = observation["commands"]
    if not result.get("actions"):
        return []
    parents, kinds = {}, {}

    def walk(n, parent):
        kinds[n["name"]] = n["type"]
        parents.setdefault(n["name"], set()).update({parent} - {None})
        for c in n.get("children") or []:
            walk(c, n["name"])

    def out(key):
        c = cmds.get(key) or {}
        return (c.get("stdout") or "") if c.get("rc", 0) == 0 else ""

    for n in json.loads(cmds["lsblk"]["stdout"])["blockdevices"]:
        walk(n, None)
    by_base = {n.rsplit("/", 1)[-1]: n for n in kinds}
    alias = {}
    for key in cmds:
        kind, _, name = key.partition(":")
        if kind == "resolve":
            alias[f"/dev/disk/by-id/{name}"] = out(key).strip()
        elif kind == "sfdisk" and out(key):
            for p in json.loads(out(key))["partitiontable"].get("partitions", []):
                alias[f"/dev/disk/by-partuuid/{p['uuid'].lower()}"] = p["node"]
        elif kind == "mdadm-detail":
            for u in re.findall(r"(?m)^MD_UUID=(\S+)$", out(key)):
                alias[f"/dev/disk/by-id/md-uuid-{u.lower()}"] = f"/dev/{name}"
        elif kind == "wipefs" and out(key).strip() and name in by_base:
            for sig in json.loads(out(key))["signatures"]:
                if sig.get("uuid"):
                    alias[f"/dev/disk/by-uuid/{sig['uuid'].lower()}"] = by_base[name]
    hw = {out("resolve:" + d).strip() for d in decl["hardware_drives"]} - {""}

    def disks(name):
        seen, todo = {name}, [name]
        while todo:
            for p in parents.get(todo.pop(), ()):
                if p not in seen:
                    seen.add(p)
                    todo.append(p)
        return {n for n in seen if kinds[n] == "disk"}

    def strings(v):
        if isinstance(v, str):
            yield v
        elif isinstance(v, dict):
            for x in v.values():
                yield from strings(x)
        elif isinstance(v, list):
            for x in v:
                yield from strings(x)

    bad = []
    for a in result["actions"]:
        found = set(strings(a)) | ({"/dev/mapper/" + a["mapper"]} if a.get("mapper") else set())
        names = {alias.get(s) or alias.get(s.lower()) or s for s in found}
        off = sorted(n for n in names if n in kinds and disks(n) - hw)
        if a.get("drive") and a["drive"] not in decl["hardware_drives"]:
            off.append(a["drive"])
        if off:
            bad.append(f"{a['action']} {a.get('target')} reaches {', '.join(off)}, off the host file's drives")
    return bad


def plan(sc=None, decl=None, observation=None):
    """The plan of a host, checked against the protected set and the host file's drives from the raw outputs alone."""
    observation = observation or render(sc or host())
    decl = decl or declared()
    result = storage_plan(observation, decl)
    assert breaches(observation, result) == []
    assert off_drives(observation, decl, result) == []
    return result


def errors(sc=None, decl=None, observation=None):
    return plan(sc, decl, observation)["errors"]


def steps(result):
    """The actions of a plan as `action target`, in order."""
    return [f"{a['action']} {a['target']}" for a in result["actions"]]


def actions(sc=None, decl=None, observation=None):
    result = plan(sc, decl, observation)
    assert result["errors"] == []
    return steps(result)


def edit(sc, key, value):
    """Overrides one command's result in a scenario: a str is the stdout of an exit 0, None removes the key."""
    sc.setdefault("override", {})[key] = {"rc": 0, "stdout": value} if isinstance(value, str) else value
    return sc


ROOT_MAPPER = f"/dev/mapper/luks-{ROOT_LUKS}"
A1, A2, A3, A4 = (pnode(DEV_A, n) for n in range(1, 5))


# Hosts as the host file describes them


def test_a_blank_host_gets_the_slice_after_the_root_and_the_whole_drive_encrypted_in_layer_order():
    result = plan()
    assert (result["errors"], result["notes"]) == ([], [])
    assert steps(result) == [
        "create_partition vms",
        "format_luks data",
        "format_luks vms",
        "open_luks data",
        "open_luks vms",
        "create_vg data",
        "create_vg vms",
    ]
    vms = uid_of(result, "create_partition")
    assert result["actions"][0] == {
        "action": "create_partition",
        "target": "vms",
        "vg": "vms",
        "drive": A,
        "drive_dev": DEV_A,
        "number": 4,
        "start": 85987328,
        "end": 85987328 + 100 * GIB // 512 - 1,
        "typecode": "8309",
        "name": "vms",
        "partuuid": vms,
        "new_table": False,
        "devs": [],
    }
    by = {(a["action"], a["target"]): a for a in result["actions"]}
    assert by["format_luks", "data"]["device"] == f"/dev/disk/by-id/{B}"
    assert by["format_luks", "vms"]["device"] == f"/dev/disk/by-partuuid/{vms}"
    assert by["create_vg", "vms"] == {
        "action": "create_vg",
        "target": "vms",
        "vg": "vms",
        "base": f"/dev/disk/by-partuuid/{vms}",
        "device": None,
        "encrypted": True,
        "replaces": [],
        "devs": [],
    }


def uid_of(result, action):
    return next(a["partuuid"] for a in result["actions"] if a["action"] == action)


def test_unencrypted_volume_groups_get_an_lvm_partition_and_no_luks():
    result = plan(decl=declared(("vms", {"on": A, "size_gib": 100}), ("data", {"on": B})))
    assert steps(result) == ["create_partition vms", "create_vg data", "create_vg vms"]
    by = {a["target"]: a for a in result["actions"] if a["action"] == "create_vg"}
    assert result["actions"][0]["typecode"] == "8e00"
    assert by["data"]["device"] == f"/dev/disk/by-id/{B}"
    assert by["vms"]["device"] == f"/dev/disk/by-partuuid/{result['actions'][0]['partuuid']}"


@pytest.mark.parametrize(
    "sc, decl",
    [(built, declared), (hdd_built, hdd_declared), (mirror_built, mirror_declared)],
    ids=["one system drive", "data array", "mirrored system"],
)
def test_a_built_host_plans_nothing(sc, decl):
    result = plan(sc(), decl())
    assert (result["errors"], result["actions"], result["notes"]) == ([], [], [])
    assert result["root_vg_uuid"] == lvm_uid("system", "vg")


def test_the_plan_carries_the_protected_set_for_the_preflight():
    assert plan(built())["protected"] == sorted([A1, A2, A3, ROOT_MAPPER, "/dev/mapper/system-root"])


def test_a_blank_data_array_is_created_from_its_drives_then_encrypted():
    result = plan(hdd_host(), hdd_declared())
    assert steps(result) == ["create_array hdd", "format_luks hdd", "open_luks hdd", "create_vg hdd"]
    array = result["actions"][0]
    assert array["members"] == [f"/dev/disk/by-id/{C}", f"/dev/disk/by-id/{D}"]
    assert array["devs"] == [DEV_C, DEV_D]
    assert result["actions"][1]["device"] == "/dev/disk/by-id/md-uuid-" + array["uuid"]


# Reading the observation


@pytest.mark.parametrize(
    "key, command",
    [
        ("lsblk", "lsblk --json --bytes --paths -o NAME,TYPE,SIZE,PKNAME,START,LOG-SEC,MOUNTPOINTS"),
        ("domains", "virsh list --all --name"),
        (f"resolve:{B}", "readlink -e /dev/disk/by-id/<id>"),
        (f"md-member:{A}", "mdadm --examine --export /dev/disk/by-id/<id>"),
    ],
)
def test_an_observation_without_a_key_is_refused_naming_it_and_its_command(key, command):
    assert errors(edit(host(), key, None)) == [f"the observation has no {key} ({command})"]


@pytest.mark.parametrize(
    "key, result, error",
    [
        ("lsblk", {"rc": 1, "stdout": ""}, "lsblk failed with exit code 1"),
        ("findmnt", "  \n", "findmnt printed nothing"),
        ("pvs", {"rc": 5, "stdout": ""}, "pvs failed with exit code 5"),
        ("lvs", '{"report": []}', "lvs isn't an LVM report"),
        ("vgs", '{"report": [{"vg": {}}]}', "vgs isn't an LVM report"),
        ("pvs-segments", "not json", "pvs-segments isn't an LVM report"),
        ("vgs", '{"report": [{"vg": []}, {"vg": []}]}', "vgs isn't an LVM report"),
    ],
    ids=["lsblk fails", "findmnt empty", "pvs fails", "no report", "rows not a list", "not json", "two reports"],
)
def test_a_command_that_fails_or_prints_no_report_is_refused_never_read_as_none(key, result, error):
    assert error in errors(edit(built(), key, result))


@pytest.mark.parametrize(
    "key, stdout, error",
    [
        ("lsblk", "not json", "lsblk isn't lsblk --json output"),
        ("lsblk", "[]", "lsblk isn't lsblk --json output"),
        ("findmnt", "not json", "findmnt isn't findmnt --json output"),
        ("fstab", "not json", "fstab isn't findmnt --fstab --json output"),
        (f"sfdisk:{B}", "not json", f"sfdisk:{B} isn't sfdisk --json output"),
        (f"sfdisk:{B}", "{}", f"sfdisk:{B} isn't sfdisk --json output"),
        ("dumpxml:web", "<domain", "dumpxml:web isn't virsh dumpxml output"),
    ],
    ids=["lsblk not json", "lsblk not an object", "findmnt", "fstab", "sfdisk not json", "sfdisk no table", "dumpxml"],
)
def test_output_that_isnt_in_its_commands_format_is_refused_naming_it(key, stdout, error):
    sc = built()
    sc["domains"] = {"web": []}
    result = plan(edit(sc, key, stdout))
    assert error in result["errors"]
    assert result["actions"] == []


@pytest.mark.parametrize(
    "key, expected",
    [
        ("fstab", ["/boot is not in /etc/fstab: it can't be told from the drive's other partitions"]),
        ("crypttab", []),
    ],
)
@pytest.mark.parametrize("rc", [1, 127])
def test_no_fstab_or_crypttab_reads_as_empty(key, expected, rc):
    assert errors(edit(host(), key, {"rc": rc, "stdout": ""})) == expected


def test_a_failing_fstab_is_refused():
    assert errors(edit(host(), "fstab", {"rc": 2, "stdout": ""}))[0] == "fstab failed with exit code 2"


def test_a_drive_that_doesnt_resolve_is_refused():
    assert errors(edit(host(), f"resolve:{B}", {"rc": 1, "stdout": ""})) == [
        f"the drive {B} isn't on the host (/dev/disk/by-id/{B} doesn't resolve)"
    ]


def test_a_drive_that_resolves_to_a_partition_is_refused():
    assert errors(edit(host(), f"resolve:{B}", A3 + "\n")) == [
        f"{B} resolves to {A3}, which is a part, not a whole drive"
    ]


def test_a_drive_that_resolves_to_a_device_lsblk_doesnt_list_is_refused():
    assert errors(edit(host(), f"resolve:{B}", "/dev/sdz\n")) == [f"{B} resolves to /dev/sdz, which lsblk doesn't list"]


def test_two_ids_for_one_drive_are_refused_naming_both():
    sc = host()
    sc["drives"]["nvme-B-alias"] = dict(sc["drives"][B])
    obs = render(sc)
    for k in ("resolve", "sfdisk", "md-member"):
        obs["commands"][f"{k}:nvme-B-alias"] = obs["commands"][f"{k}:{B}"]
    obs["commands"]["lsblk"]["stdout"] = render(host())["commands"]["lsblk"]["stdout"]
    result = errors(observation=obs, decl=declared(hardware_drives=[A, B, "nvme-B-alias"]))
    assert result == [f"{B} and nvme-B-alias in hardware.drives are the same drive {DEV_B}: list each drive once"]


def test_a_mount_findmnt_shows_and_lsblk_doesnt_is_refused():
    obs = render(host())
    tree = json.loads(obs["commands"]["lsblk"]["stdout"])
    tree["blockdevices"][0]["children"][1]["mountpoints"] = [None]
    obs["commands"]["lsblk"]["stdout"] = json.dumps(tree)
    assert errors(observation=obs) == [f"findmnt shows {A2} mounted at /boot, and lsblk doesn't"]


def test_findmnt_brackets_on_a_bind_source_are_the_device():
    obs = render(host())
    fs = json.loads(obs["commands"]["findmnt"]["stdout"])
    fs["filesystems"][0]["children"].append({"target": "/srv", "source": A2 + "[/srv]", "fstype": "ext4"})
    obs["commands"]["findmnt"]["stdout"] = json.dumps(fs)
    assert errors(observation=obs) == [f"findmnt shows {A2} mounted at /srv, and lsblk doesn't"]


def test_what_lsblk_would_print_from_udevs_database_doesnt_change_the_plan():
    obs = render(built())
    tree = json.loads(obs["commands"]["lsblk"]["stdout"])

    def stale(node):
        node.update(
            fstype="ext4", uuid="00000000-0000-4000-8000-000000000000", partuuid="00000000-0000-4000-8000-000000000001"
        )
        node.update(partlabel="stale", partn=9)
        for child in node.get("children") or []:
            stale(child)

    for node in tree["blockdevices"]:
        stale(node)
    obs["commands"]["lsblk"]["stdout"] = json.dumps(tree)
    assert plan(observation=obs) == plan(built())


# What wipefs reads on each device


@pytest.mark.parametrize(
    "result, error",
    [
        ({"rc": 1, "stdout": ""}, "wipefs:nvme1n1 failed with exit code 1"),
        ("not json", "wipefs:nvme1n1 isn't wipefs --json output"),
        ({"rc": 0, "stdout": '{"sigs": []}'}, "wipefs:nvme1n1 isn't wipefs --json output"),
        (None, "the observation has no wipefs:nvme1n1"),
    ],
    ids=["fails", "not json", "wrong shape", "missing"],
)
def test_a_wipefs_reading_that_fails_or_isnt_its_output_is_refused_not_read_as_blank(result, error):
    assert errors(edit(host(), "wipefs:nvme1n1", result)) == [error]


def wipefs(*signs):
    return json.dumps({"signatures": [{"type": t, "uuid": u} for t, u in signs]})


def test_a_second_signature_of_a_kept_kind_is_refused_saying_how_to_clear_it():
    sc = edit(
        built(), "wipefs:nvme1n1", wipefs(("crypto_LUKS", DATA_LUKS), ("xfs", "f0000000-0000-4000-8000-000000000001"))
    )
    assert errors(sc) == [
        f"{DEV_B} carries several signatures (crypto_LUKS, xfs), one of a kind the role keeps: check it by hand; "
        f"`wipefs --all {DEV_B}` clears it if nothing on it is needed"
    ]


def test_leftover_mixed_signatures_on_a_drive_that_holds_nothing_kept_are_wiped_naming_them():
    sc = edit(host(), "wipefs:nvme1n1", wipefs(("xfs", None), ("zfs_member", None)))
    result = plan(sc)
    wipe = result["actions"][0]
    assert steps(result)[0] == f"wipe_drive {B}"
    assert wipe["holds"] == ["mixed signatures (xfs, zfs_member)"]


def test_mixed_signatures_on_a_slice_partition_are_what_its_volume_group_replaces():
    sc = built()
    del sc["drives"][A]["partitions"][3]["content"]
    sc["drives"][A]["partitions"][3]["type"] = T_LVM
    edit(sc, "wipefs:nvme0n1p4", wipefs(("xfs", None), ("ext4", None)))
    result = plan(sc, declared(("vms", {"on": A, "size_gib": 100}), ("data", {"on": B, "encrypted": True})))
    assert result["errors"] == []
    assert [a["replaces"] for a in result["actions"] if a["action"] == "create_vg" and a["target"] == "vms"] == [
        ["mixed signatures (ext4, xfs)"]
    ]


@pytest.mark.parametrize(
    "stdout, error",
    [
        (wipefs(), f"the kernel has a LUKS mapping on {DEV_B}, and wipefs finds nothing on it"),
        (
            wipefs(("xfs", "f0000000-0000-4000-8000-000000000001")),
            f"the kernel has a LUKS mapping on {DEV_B}, and wipefs finds xfs on it",
        ),
    ],
    ids=["nothing", "another filesystem"],
)
def test_a_device_wipefs_reads_as_something_else_than_the_kernel_has_open_is_refused(stdout, error):
    assert error in errors(edit(built(), "wipefs:nvme1n1", stdout))


def test_a_partition_table_wipefs_finds_and_sfdisk_misses_is_refused():
    assert errors(edit(host(), "wipefs:nvme1n1", wipefs(("PMBR", None), ("gpt", None)))) == [
        f"wipefs finds a partition table (gpt, PMBR) on {DEV_B}, and sfdisk reads none"
    ]


def test_a_partition_table_sfdisk_reads_and_wipefs_misses_is_refused():
    assert errors(edit(host(), "wipefs:nvme0n1", wipefs())) == [
        f"sfdisk reads a gpt partition table on {DEV_A}, and wipefs finds none"
    ]


def test_signatures_off_the_host_files_drives_are_never_read():
    sc = host()
    sc["unlisted"] = {"usb-X": {"dev": "/dev/sdz", "size": 8 * GIB}}
    assert errors(edit(sc, "wipefs:sdz", None)) == []


# What LVM reports


def lvm_rows(obs, key):
    return json.loads(obs["commands"][key]["stdout"])["report"][0].popitem()[1]


def set_rows(obs, key, rows):
    kind = list(json.loads(obs["commands"][key]["stdout"])["report"][0])[0]
    obs["commands"][key]["stdout"] = json.dumps({"report": [{kind: rows}]})
    return obs


DATA_MAPPER = f"/dev/mapper/luks-{DATA_LUKS}"


def test_two_volume_groups_with_one_name_are_refused():
    obs = render(built())
    vgs = lvm_rows(obs, "vgs")
    data = next(v for v in vgs if v["vg_name"] == "data")
    data["vg_name"] = "vms"
    for rows in ("pvs", "pvs-all"):
        set_rows(
            obs, rows, [dict(p, vg_name="vms") if p["vg_uuid"] == data["vg_uuid"] else p for p in lvm_rows(obs, rows)]
        )
    set_rows(obs, "vgs", vgs)
    uuids = ", ".join(sorted([data["vg_uuid"], lvm_uid("vms", "vg")]))
    assert errors(observation=obs) == [f"two volume groups are named vms ({uuids}): rename one by hand"]


def test_lvm_reports_that_disagree_with_each_other_are_refused_not_read_as_fewer_volume_groups():
    obs = render(built())
    set_rows(obs, "vgs", [v for v in lvm_rows(obs, "vgs") if v["vg_name"] != "data"])
    u = lvm_uid("data", "vg")
    assert errors(observation=obs) == [
        f"pvs shows {DATA_MAPPER} in the volume group data ({u}), which vgs doesn't list"
    ]


def test_a_logical_volume_in_a_volume_group_vgs_doesnt_list_is_refused():
    obs = render(built())
    set_rows(
        obs, "lvs", lvm_rows(obs, "lvs") + [dict(lvm_rows(obs, "lvs")[0], lv_name="x", vg_uuid="nope", vg_name="gone")]
    )
    assert errors(observation=obs) == ["lvs shows x in the volume group gone (nope), which vgs doesn't list"]


def test_a_volume_group_whose_physical_volume_count_differs_from_pvs_is_refused():
    obs = render(built())
    set_rows(obs, "vgs", [dict(v, pv_count="2") if v["vg_name"] == "data" else v for v in lvm_rows(obs, "vgs")])
    assert errors(observation=obs) == ["vgs counts 2 physical volumes in data, and pvs shows 1"]


def test_segments_that_dont_account_for_the_allocated_extents_are_refused():
    obs = render(built())
    set_rows(
        obs,
        "pvs-all",
        [dict(p, pv_pe_alloc_count="7") if p["vg_name"] == "data" else p for p in lvm_rows(obs, "pvs-all")],
    )
    assert errors(observation=obs) == [f"pvs-segments accounts for 0 of the 7 allocated extents of {DATA_MAPPER}"]


def test_segments_that_dont_cover_every_extent_are_refused():
    obs = render(built())
    set_rows(obs, "pvs-segments", [s for s in lvm_rows(obs, "pvs-segments") if s["pv_name"] != DATA_MAPPER])
    n = (512 * GIB - 16 * MIB - MIB) // EXTENT
    assert errors(observation=obs) == [f"pvs-segments covers 0 of the {n} extents of {DATA_MAPPER}"]


def test_a_logical_volume_whose_attributes_cant_be_read_is_refused_not_read_as_closed():
    obs = render(built())
    set_rows(obs, "lvs", [dict(lv, lv_attr="-wi") for lv in lvm_rows(obs, "lvs")])
    assert errors(observation=obs) == ["can't read the attributes of the logical volume /dev/system/root (-wi)"]


def test_lvm_reporting_a_physical_volume_wipefs_finds_no_signature_on_is_refused():
    obs = render(built())
    obs["commands"][f"wipefs:luks-{DATA_LUKS}"]["stdout"] = wipefs()
    assert errors(observation=obs) == [
        f"LVM reports {DATA_MAPPER} as a physical volume of data, and wipefs finds no LVM signature on it: check it by hand"
    ]


def test_an_lvm_signature_lvm_doesnt_report_is_refused():
    sc = host()
    sc["drives"][B]["content"] = {"fs": "ext4"}
    obs = edit(sc, "wipefs:nvme1n1", wipefs(("LVM2_member", "a0000000-0000-4000-8000-0000000000f1")))
    assert errors(obs) == [f"wipefs finds an LVM signature on {DEV_B} that LVM doesn't report: check it by hand"]


def test_a_physical_volume_lsblk_doesnt_list_is_refused():
    obs = render(built())
    set_rows(
        obs,
        "pvs-all",
        lvm_rows(obs, "pvs-all") + [dict(lvm_rows(obs, "pvs-all")[0], pv_name="/dev/sdq", vg_uuid="", vg_name="")],
    )
    assert errors(observation=obs) == ["LVM reports /dev/sdq as a physical volume, which lsblk doesn't list"]


def hdd_plain():
    """hdd_built() with the hdd volume group straight on its array, unencrypted."""
    sc = hdd_built()
    sc["arrays"]["hdd"]["content"] = {"pv": {"vg": "hdd", "lvs": []}}
    return sc


def hdd_plain_declared():
    d = hdd_declared()
    d["storage"]["volume_groups"]["hdd"] = {"on": "hdd"}
    return d


def test_a_device_lvm_names_by_its_md_name_is_the_one_lsblk_names_by_kernel_name():
    obs = render(hdd_plain())
    for rows in ("pvs", "pvs-all", "pvs-segments"):
        set_rows(
            obs, rows, [dict(p, pv_name=p["pv_name"].replace("/dev/md127", "/dev/md/hdd")) for p in lvm_rows(obs, rows)]
        )
    assert plan(observation=obs, decl=hdd_plain_declared())["errors"] == []
    assert plan(observation=obs, decl=hdd_plain_declared())["actions"] == []


def plain_built():
    """built() with vms and data unencrypted: each volume group's physical volume straight on its device."""
    sc = host()
    part = vms_part()
    part.update(type=T_LVM, content={"pv": {"vg": "vms", "lvs": []}})
    sc["drives"][A]["partitions"].append(part)
    sc["drives"][B]["content"] = {"pv": {"vg": "data", "lvs": []}}
    return sc


def plain_declared():
    return declared(("vms", {"on": A, "size_gib": 100}), ("data", {"on": B}))


@pytest.mark.parametrize(
    "device, path",
    [
        (DEV_B, f"/dev/disk/by-id/{B}"),
        (A4, f"/dev/disk/by-partuuid/{uid(A, 4, 'part')}"),
    ],
    ids=["by-id", "by-partuuid"],
)
def test_a_physical_volume_lvm_names_by_a_stable_path_is_the_device_lsblk_names(device, path):
    obs = render(plain_built())
    for rows in ("pvs", "pvs-all", "pvs-segments"):
        set_rows(obs, rows, [dict(p, pv_name=path) if p["pv_name"] == device else p for p in lvm_rows(obs, rows)])
    assert plan(observation=obs, decl=plain_declared()) == plan(plain_built(), plain_declared())


def test_a_physical_volume_named_by_its_arrays_md_uuid_path_is_the_array():
    obs = render(hdd_plain())
    path = "/dev/disk/by-id/md-uuid-" + md_uid("hdd", "md").upper()
    for rows in ("pvs", "pvs-all", "pvs-segments"):
        set_rows(obs, rows, [dict(p, pv_name=p["pv_name"].replace("/dev/md127", path)) for p in lvm_rows(obs, rows)])
    assert plan(observation=obs, decl=hdd_plain_declared())["actions"] == []


# What md reports


def test_mdadm_missing_while_lsblk_shows_an_array_is_refused():
    result = errors(edit(hdd_built(), "mdadm-examine", {"rc": 127, "stdout": ""}), hdd_declared())
    assert result[0] == "mdadm isn't installed, and /dev/md127 is an md array"


def test_mdadm_missing_while_wipefs_finds_an_md_signature_is_refused():
    sc = hdd_host()
    sc["drives"][C]["content"] = {"md": "old"}
    sc["arrays"] = {"old": {}}
    result = errors(edit(sc, "mdadm-examine", {"rc": 127, "stdout": ""}), hdd_declared())
    assert result[0] == f"mdadm isn't installed, and {DEV_C} has an md signature"


@pytest.mark.parametrize(
    "result",
    [{"rc": 0, "stdout": ""}, {"rc": 1, "stdout": ""}],
    ids=["prints nothing", "exits 1 with nothing"],
)
def test_an_assembled_array_mdadm_examine_scan_doesnt_list_is_refused_never_rebuilt(result):
    u = md_uid("hdd", "md")
    assert errors(edit(hdd_built(), "mdadm-examine", result), hdd_declared()) == [
        f"the md superblock on {DEV_C} (array host:hdd) isn't in mdadm --examine --scan",
        f"the md superblock on {DEV_D} (array host:hdd) isn't in mdadm --examine --scan",
        f"/dev/md127 ({u}) isn't in mdadm --examine --scan",
    ]


def test_an_array_without_mdadm_detail_is_refused():
    assert errors(edit(hdd_built(), "mdadm-detail:md127", None), hdd_declared()) == [
        "the observation has no mdadm-detail:md127"
    ]


@pytest.mark.parametrize(
    "key, result",
    [
        ("md-degraded:md127", None),
        ("md-degraded:md127", "x\n"),
        ("mdadm-detail:md127", "MD_LEVEL=raid1\n"),
    ],
    ids=["no degraded count", "degraded not a number", "no uuid"],
)
def test_an_array_whose_detail_or_degraded_count_cant_be_read_is_refused(key, result):
    assert "can't read mdadm --detail or the degraded count of /dev/md127" in errors(
        edit(hdd_built(), key, result), hdd_declared()
    )


def test_an_md_signature_mdadm_examine_of_the_drive_doesnt_show_is_refused():
    result = errors(edit(hdd_built(), f"md-member:{C}", {"rc": 1, "stdout": ""}), hdd_declared())
    assert result[0] == f"wipefs finds an md signature on {DEV_C}, and mdadm --examine of {C} shows no superblock"


def test_a_superblock_wipefs_doesnt_find_is_refused():
    result = errors(edit(hdd_built(), "wipefs:sda", wipefs()), hdd_declared())
    assert (
        f"mdadm --examine of {C} shows the superblock of host:hdd, and wipefs finds no md signature on {DEV_C}"
        in result
    )


def test_a_superblock_mdadm_printed_with_a_failing_exit_is_refused():
    obs = render(hdd_built())
    obs["commands"][f"md-member:{C}"]["rc"] = 2
    assert errors(observation=obs, decl=hdd_declared()) == [f"mdadm --examine of {C} printed a superblock and exited 2"]


def test_mdadm_examine_of_a_drive_that_prints_only_its_partition_table_means_no_superblock():
    sc = edit(
        host(), f"md-member:{A}", "ID_PART_TABLE_UUID=a0000000-0000-4000-8000-000000000000\nID_PART_TABLE_TYPE=gpt\n"
    )
    assert errors(sc) == []


def test_mdadm_missing_on_a_drive_skips_comparing_its_superblock():
    assert errors(edit(hdd_built(), f"md-member:{C}", {"rc": 127, "stdout": ""}), hdd_declared())[0].startswith(
        f"hdd: the members of the array hdd disagree: {DEV_C} no superblock"
    )


@pytest.mark.parametrize("sc, decl", [(host, declared), (hdd_built, hdd_declared)], ids=["no arrays", "a data array"])
def test_mdadm_examine_scans_exit_code_decides_nothing(sc, decl):
    obs = render(sc())
    obs["commands"]["mdadm-examine"]["rc"] = 1
    assert plan(observation=obs, decl=decl()) == plan(sc(), decl())


def test_mdadm_detail_and_examine_scan_naming_different_members_are_refused():
    sc = hdd_built()
    sc["arrays"]["hdd"]["superblock_members"] = [DEV_C]
    assert errors(sc, hdd_declared()) == [
        f"the md superblock on {DEV_D} (array host:hdd) isn't in mdadm --examine --scan",
        f"mdadm --detail of /dev/md127 names {DEV_C}, {DEV_D}, and mdadm --examine --scan names {DEV_C}",
    ]


def test_an_array_whose_superblocks_name_members_by_by_id_path_is_found_and_kept():
    sc = hdd_built()
    sc["arrays"]["hdd"]["superblock_members"] = [f"/dev/disk/by-id/{C}", f"/dev/disk/by-id/{D}"]
    assert actions(sc, hdd_declared()) == []


def test_an_array_mdadm_lists_without_a_name_is_found_by_its_device_path():
    sc = hdd_built()
    sc["arrays"]["hdd"].update(name="hdd", examine_name=False)
    assert actions(sc, hdd_declared()) == []


def test_examine_scan_lines_between_an_array_and_its_devices_are_skipped():
    obs = render(hdd_built())
    obs["commands"]["mdadm-examine"]["stdout"] = obs["commands"]["mdadm-examine"]["stdout"].replace(
        "\n   devices=", "\n   spares=0\n   devices="
    )
    assert plan(observation=obs, decl=hdd_declared())["actions"] == []


# What cryptsetup reports


def test_a_luks_header_without_its_dump_is_refused():
    assert errors(edit(built(), "luks-dump:nvme1n1", None)) == ["the observation has no luks-dump:nvme1n1"]


def test_a_luks_header_whose_dump_fails_is_refused_rather_than_erased():
    assert errors(edit(built(), "luks-dump:nvme1n1", {"rc": 1, "stdout": ""})) == [
        "luks-dump:nvme1n1 failed with exit code 1",
        f"can't read the LUKS header on {DEV_B}: luksDump shows UUID none, wipefs {DATA_LUKS}",
    ]


def test_a_luks_dump_of_another_header_is_refused():
    other = "c0000000-0000-4000-8000-0000000000ff"
    stdout = render(built())["commands"]["luks-dump:nvme1n1"]["stdout"].replace(DATA_LUKS, other)
    assert errors(edit(built(), "luks-dump:nvme1n1", stdout)) == [
        f"can't read the LUKS header on {DEV_B}: luksDump shows UUID {other}, wipefs {DATA_LUKS}"
    ]


def test_a_luks_mapping_without_its_status_is_refused():
    assert errors(edit(built(), f"crypt-status:luks-{DATA_LUKS}", None)) == [
        f"the observation has no crypt-status:luks-{DATA_LUKS}"
    ]


@pytest.mark.parametrize(
    "stdout",
    ["  type: LUKS2\n  size:  100 sectors\n", "  device:  /dev/nvme1n1\n  size:  0 sectors\n"],
    ids=["no device", "no size"],
)
def test_a_luks_mapping_whose_status_cant_be_read_is_refused(stdout):
    assert errors(edit(built(), f"crypt-status:luks-{DATA_LUKS}", stdout)) == [
        f"can't read the status of the LUKS mapping {DATA_MAPPER}"
    ]


def test_a_luks_mapping_whose_status_names_another_device_than_lsblk_is_refused():
    sc = built()
    sc["drives"][B]["content"]["luks"]["status_device"] = "/dev/sdq"
    assert errors(sc) == [f"cryptsetup status of {DATA_MAPPER} names /dev/sdq, and lsblk shows it on {DEV_B}"]


# What libvirt reports


def test_virsh_list_failing_is_refused():
    assert errors(edit(host(), "domains", {"rc": 1, "stdout": ""})) == [
        "virsh list failed with exit code 1: libvirt is installed and didn't answer"
    ]


def test_virsh_missing_means_libvirt_isnt_installed_yet_so_no_vms():
    assert errors(edit(host(), "domains", {"rc": 127, "stdout": ""})) == []


@pytest.mark.parametrize(
    "key, result, error",
    [
        ("dumpxml:web", None, "the observation has no dumpxml:web"),
        ("dumpxml:web", {"rc": 1, "stdout": ""}, "dumpxml:web failed with exit code 1"),
        ("vm-disk:web:vda", None, "the observation has no vm-disk:web:vda"),
        ("vm-disk:web:vda", {"rc": 1, "stdout": ""}, "vm-disk:web:vda failed with exit code 1"),
    ],
    ids=["no definition", "definition fails", "no disk lookup", "disk lookup fails"],
)
def test_a_vm_whose_definition_or_disk_cant_be_read_is_refused_not_read_as_using_nothing(key, result, error):
    sc = built()
    sc["domains"] = {"web": [{"dev": DEV_B}]}
    assert errors(edit(sc, key, result)) == [error]


def test_a_vm_disk_path_that_names_no_device_holds_nothing():
    sc = host()
    sc["drives"][B]["partitions"] = [{"n": 1, "start": 2048, "size": 2048, "content": {"fs": "ext4"}}]
    sc["domains"] = {"web": [{"dev": "/dev/gone"}, {"pool": "vms", "volume": "web"}]}
    assert actions(sc, declared(("vms", {"on": A, "size_gib": 100, "encrypted": True}))) == [
        f"wipe_drive {B}",
        "create_partition vms",
        "format_luks vms",
        "open_luks vms",
        "create_vg vms",
    ]


@pytest.mark.parametrize(
    "disk",
    [
        "<disk type='file' device='cdrom'><target dev='sda' bus='sata'/></disk>",
        "<disk type='file'><source file='/var/lib/x.iso'/><target dev='sdb'/></disk>",
    ],
    ids=["no source", "a file"],
)
def test_a_vm_disk_that_is_no_block_device_or_volume_holds_nothing(disk):
    sc = built()
    sc["domains"] = {"web": []}
    edit(sc, "dumpxml:web", f"<domain><devices>{disk}</devices></domain>")
    assert actions(sc, declared(VMS_DECL))[:2] == ["retire_pool data", "remove_vg data"]


# The host file's storage block


def with_vgs(decl, **vgs):
    """A host file with exactly these volume groups."""
    decl["storage"]["volume_groups"] = vgs
    return decl


def plain_root():
    """host() with its root unencrypted: the root's volume group straight on partition 3."""
    sc = host()
    sc["drives"][A]["partitions"][2]["content"] = {"pv": root_pv()}
    sc["crypttab"] = ""
    return sc


@pytest.mark.parametrize("name", ["system", "images"])
def test_a_volume_group_named_system_or_images_is_refused(name):
    assert errors(decl=with_vgs(declared(), **{name: {"on": B}})) == [
        f"the volume group {name} is reserved: system is the root's volume group, images is the dir pool"
    ]


def test_an_encrypted_volume_group_on_an_unencrypted_system_is_refused():
    decl = declared(("vms", {"on": A, "size_gib": 100, "encrypted": True}))
    decl["storage"]["system"]["encrypted"] = False
    assert errors(plain_root(), decl) == [
        "the volume group vms is encrypted, and the system isn't: an encrypted volume group needs an encrypted root, "
        "where its keyfile lives"
    ]


def test_an_unencrypted_root_plans_unencrypted_volume_groups():
    decl = plain_declared()
    decl["storage"]["system"]["encrypted"] = False
    assert actions(plain_root(), decl) == ["create_partition vms", "create_vg data", "create_vg vms"]


def test_encrypted_volume_groups_without_a_passphrase_are_refused():
    assert errors(decl=declared(has_passphrase=False)) == [
        "luks_passphrase isn't set, and the volume groups data, vms are encrypted"
    ]


@pytest.mark.parametrize(
    "vgs, error",
    [
        (
            {"vms": {"on": A, "size_gib": 100}, "more": {"on": A}, "rest": {"on": A}},
            "the system drive carries the volume groups more and rest without a size_gib: at most one can take the rest "
            "of the drive",
        ),
        (
            {"data": {"on": "nvme-Z"}},
            "the volume group data is on nvme-Z, which is neither an array nor a drive in hardware.drives",
        ),
        ({"data": {"on": B}, "more": {"on": B}}, f"{B} is used by the volume group data and the volume group more"),
        ({"data": {"on": B}, "s": {"on": B, "size_gib": 10}}, f"{B} is used by the volume group data and the slices s"),
    ],
    ids=["two unsized on the system drive", "unknown device", "one drive twice", "whole and sliced"],
)
def test_volume_groups_that_cant_share_their_device_are_refused(vgs, error):
    assert errors(decl=with_vgs(declared(), **vgs)) == [error]


@pytest.mark.parametrize(
    "change, expected",
    [
        (
            lambda d: d["storage"]["volume_groups"].update(more={"on": "hdd"}),
            ["the array hdd is used by the volume group hdd and the volume group more"],
        ),
        (
            lambda d: d["storage"]["volume_groups"].update(more={"on": C}),
            [f"{C} is used by the array hdd and the volume group more"],
        ),
        (
            lambda d: d["storage"]["volume_groups"]["hdd"].update(size_gib=10),
            ["the volume group hdd takes a slice of the array hdd: an array is used whole"],
        ),
        (
            lambda d: d["storage"]["volume_groups"].pop("hdd"),
            [
                "the array hdd carries no volume group, so nothing can use it: put a volume group on it, or remove it from storage.arrays"
            ],
        ),
        (lambda d: d["hardware_drives"].remove(D), [f"the array member {D} isn't in hardware.drives"]),
    ],
    ids=[
        "two volume groups on an array",
        "a member used by a volume group",
        "a slice of an array",
        "an array unused",
        "a member not a drive",
    ],
)
def test_an_array_is_used_whole_by_one_volume_group(change, expected):
    decl = hdd_declared()
    change(decl)
    assert errors(hdd_host(), decl) == expected


@pytest.mark.parametrize(
    "vgs, extra, expected",
    [
        (
            {"vms": {"on": "system", "encrypted": True}, "more": {"on": "system"}},
            {},
            [
                "the system array carries the volume groups more and vms without a size_gib: at most one can take the "
                "rest of its drives"
            ],
        ),
        (
            {"vms": {"on": H1}},
            {},
            [f"the volume group vms is on {H1}, a drive of the system array system: put it on the array"],
        ),
        (
            {"vms": {"on": "system"}},
            {"vms": {"raid": 1, "drives": []}},
            [
                "the volume group vms on the system array has the name of the array vms: its mirror is /dev/md/vms too",
                "the array vms carries no volume group, so nothing can use it: put a volume group on it, or remove it "
                "from storage.arrays",
            ],
        ),
    ],
    ids=["two unsized", "on a drive of the system array", "named like an array"],
)
def test_volume_groups_on_a_mirrored_system_go_on_its_array(vgs, extra, expected):
    decl = with_vgs(mirror_declared(), **vgs)
    decl["storage"]["arrays"].update(extra)
    assert errors(mirrored(), decl) == expected


def test_a_system_array_drive_outside_hardware_drives_is_refused():
    decl = no_vms()
    decl["storage"]["arrays"]["system"]["drives"].append("ata-X")
    assert errors(mirrored(), decl) == ["the array member ata-X isn't in hardware.drives"]


# The system drive: what the install made, and what is never touched


def test_a_root_lsblk_doesnt_list_is_refused():
    obs = render(host())
    fs = json.loads(obs["commands"]["findmnt"]["stdout"])
    fs["filesystems"][0]["source"] = "rootfs"
    obs["commands"]["findmnt"]["stdout"] = json.dumps(fs)
    assert errors(observation=obs) == ["the root's device (findmnt /) isn't in lsblk"]


def test_a_root_on_md_is_refused_when_storage_system_on_names_a_drive():
    decl = with_vgs(mirror_declared(), **{})
    decl["storage"]["system"]["on"] = H1
    del decl["storage"]["arrays"]
    assert errors(mirrored(), decl) == [
        f"the root is on an md array (/dev/md2), and storage.system.on {H1} names a drive, not an array. {REINSTALL}"
    ]


def test_a_root_on_two_disks_is_refused():
    sc = host()
    sc["drives"][B]["content"] = {"pv": dict(root_pv(), lvs=[dict(root_pv()["lvs"][0], segments=[[0, 10]])])}
    assert errors(sc, with_vgs(declared())) == [
        f"the root sits on 2 disks ({DEV_B}, {DEV_A}); one is expected. {REINSTALL}"
    ]


def test_a_system_drive_outside_hardware_drives_is_refused():
    decl = with_vgs(declared())
    decl["storage"]["system"]["on"] = "nvme-Z"
    assert errors(decl=decl) == ["storage.system.on nvme-Z isn't in hardware.drives"]


@pytest.mark.parametrize(
    "drives, on, error",
    [
        ([A, B], B, f"the disk under / is {DEV_A} ({A}), not storage.system.on {B}. {REINSTALL}"),
        ([B], B, f"the disk under / is {DEV_A} (not in hardware.drives), not storage.system.on {B}. {REINSTALL}"),
    ],
    ids=["another drive", "a drive the host file lacks"],
)
def test_a_system_drive_that_isnt_the_disk_under_root_is_refused(drives, on, error):
    decl = with_vgs(declared(hardware_drives=drives))
    decl["storage"]["system"]["on"] = on
    assert errors(decl=decl) == [error]


def test_a_root_that_isnt_a_logical_volume_is_refused():
    sc = host()
    sc["drives"][A]["partitions"][2]["content"] = {"fs": "xfs", "mount": "/"}
    assert errors(sc, with_vgs(declared())) == [
        f"the root isn't a logical volume on one partition of {DEV_A}. {REINSTALL}"
    ]


@pytest.mark.parametrize(
    "sc, system, error",
    [
        (host, {"encrypted": False}, f"the root is encrypted, and storage.system.encrypted is false. {REINSTALL}"),
        (
            plain_root,
            {"encrypted": True},
            f"the root is not encrypted, and storage.system.encrypted is true. {REINSTALL}",
        ),
        (host, {"fs": "ext4"}, f"the root's filesystem is xfs, not ext4. {REINSTALL}"),
    ],
    ids=["encrypted", "not encrypted", "filesystem"],
)
def test_a_root_whose_encryption_or_filesystem_isnt_the_declared_one_is_refused(sc, system, error):
    decl = with_vgs(declared())
    decl["storage"]["system"].update(system)
    assert errors(sc(), decl) == [error]


def test_a_system_drive_whose_table_isnt_gpt_is_refused():
    sc = host()
    sc["drives"][A]["table"] = "dos"
    assert errors(sc) == [f"{DEV_A} ({A}) has a dos partition table, not GPT. {REINSTALL}"]


def test_a_system_drive_without_a_partition_table_is_refused():
    sc = edit(edit(host(), f"sfdisk:{A}", {"rc": 1, "stdout": ""}), "wipefs:nvme0n1", wipefs())
    assert errors(sc) == [f"{DEV_A} ({A}) has no partition table, not GPT. {REINSTALL}"]


def test_a_system_drive_without_a_bios_boot_or_efi_partition_is_refused():
    sc = host()
    sc["drives"][A]["partitions"][0]["type"] = LINUX
    assert errors(sc) == [f"{DEV_A} ({A}) has no BIOS boot or EFI partition. {REINSTALL}"]


@pytest.mark.parametrize(
    "system, error",
    [
        ({"boot_gib": 2}, f"/boot ({A2}) is 1.00 GiB, not boot_gib 2. {REINSTALL}"),
        ({"root_gib": 50}, f"the root's partition ({A3}) is 40.00 GiB, not root_gib 50. {REINSTALL}"),
    ],
    ids=["boot", "root"],
)
def test_boot_or_a_root_partition_whose_size_isnt_the_declared_one_is_refused(system, error):
    decl = declared()
    decl["storage"]["system"].update(system)
    assert errors(decl=decl) == [error]


def test_boot_off_the_system_drive_is_refused():
    sc = host()
    boot = sc["drives"][A]["partitions"].pop(1)
    sc["drives"][B]["partitions"] = [dict(boot, n=1)]
    assert errors(sc, with_vgs(declared())) == [
        f"/boot ({pnode(DEV_B, 1)}) isn't a partition of the system drive. {REINSTALL}"
    ]


@pytest.mark.parametrize(
    "fstab, mounted, error",
    [
        (
            [{"target": "/", "source": "/dev/mapper/system-root"}],
            True,
            "/boot is not in /etc/fstab: it can't be told from the drive's other partitions",
        ),
        (
            [{"target": "/boot", "source": "UUID=b0000000-0000-4000-8000-000000000002"}],
            False,
            "/boot is in /etc/fstab but not mounted: mount it, then run again",
        ),
        (
            [{"target": "/boot", "source": "UUID=b0000000-0000-4000-8000-0000000000ff"}],
            True,
            f"/boot in /etc/fstab (UUID=b0000000-0000-4000-8000-0000000000ff) isn't the device mounted there ({A2})",
        ),
        (
            [{"target": "/boot", "source": A3}],
            True,
            f"/boot in /etc/fstab ({A3}) isn't the device mounted there ({A2})",
        ),
    ],
    ids=["not in fstab", "not mounted", "another uuid", "another device"],
)
def test_boot_is_the_device_fstab_names_and_that_is_mounted_there(fstab, mounted, error):
    sc = host()
    sc["fstab"] = fstab
    if not mounted:
        del sc["drives"][A]["partitions"][1]["content"]["mount"]
    assert errors(sc) == [error]


@pytest.mark.parametrize(
    "source",
    ["UUID=B0000000-0000-4000-8000-000000000002", "PARTUUID=a0000000-0000-4000-8000-000000000002", A2],
    ids=["uuid in any case", "partuuid", "device"],
)
def test_boot_in_fstab_is_found_by_uuid_partuuid_or_device(source):
    sc = host()
    sc["fstab"] = [{"target": "/boot", "source": source}]
    assert errors(sc) == []


# A system on a mirror: what the install made, and what is never touched

DEV_H1, DEV_H2 = DEV_C, DEV_D


def no_vms(decl=None):
    return with_vgs(decl or mirror_declared())


def test_a_root_not_on_md_is_refused_when_storage_system_on_names_an_array():
    decl = with_vgs(declared())
    decl["storage"]["arrays"] = {"sys": {"raid": 1, "drives": [A, B]}}
    decl["storage"]["system"]["on"] = "sys"
    assert errors(decl=decl) == [
        f"the root isn't on an md array, and storage.system.on sys names an array. {REINSTALL}"
    ]


def mirror_with(change, decl_change=None):
    sc = mirrored()
    change(sc)
    decl = no_vms()
    if decl_change:
        decl_change(decl)
    return errors(sc, decl)


def extra_drive(content):
    def change(sc):
        sc["drives"]["ata-X"] = {"dev": "/dev/sdc", "size": 1024 * GIB, **content}

    return change


def add_x(decl):
    decl["hardware_drives"].append("ata-X")


def test_a_mirrored_root_on_raid0_is_refused():
    assert mirror_with(lambda sc: sc["arrays"]["2"].update(level="raid0")) == [
        f"the root's array /dev/md2 is raid0, not RAID1. {REINSTALL}"
    ]


def test_a_mirrored_root_on_two_stacked_arrays_is_refused():
    sc = mirrored()
    luks = sc["arrays"]["2"].pop("content")
    sc["arrays"]["2"]["content"] = {"md": "3"}
    sc["arrays"]["3"] = {"name": "rescue:3", "dev": "/dev/md3", "size": 42915069952 - 128 * MIB, "content": luks}
    luks["luks"]["content"]["pv"]["lvs"][0]["extents"] = 10000
    assert errors(sc, no_vms()) == [f"the root sits on 2 md arrays (/dev/md3, /dev/md2); one is expected. {REINSTALL}"]


def test_a_mirrored_root_with_a_member_off_the_system_drives_is_refused():
    part = {"partitions": [{"n": 1, "start": 2048, "size": 83886080, "content": {"md": "2"}}]}
    assert mirror_with(extra_drive(part), add_x) == [
        f"the root's array /dev/md2 has the member /dev/sdc1 on ata-X, which isn't a drive of the array system. {REINSTALL}"
    ]


def test_a_mirrored_root_with_no_member_on_the_declared_drives_is_refused():
    def decl(d):
        d["hardware_drives"] += ["ata-X", "ata-Y"]
        d["storage"]["arrays"]["system"]["drives"] = ["ata-X", "ata-Y"]

    def sc(s):
        s["drives"]["ata-X"] = {"dev": "/dev/sdc", "size": 1024 * GIB}
        s["drives"]["ata-Y"] = {"dev": "/dev/sde", "size": 1024 * GIB}

    assert mirror_with(sc, decl) == [
        "the root's array /dev/md2 has no member on a drive of the array system (ata-X, ata-Y): the running root isn't "
        f"the system the host file describes. {REINSTALL}"
    ]


def test_a_mirrored_root_with_two_members_on_one_drive_is_refused():
    def sc(s):
        s["drives"][H1]["partitions"].append({"n": 5, "start": 86511616, "size": 83886080, "content": {"md": "2"}})

    assert mirror_with(sc) == [f"the root's array /dev/md2 has 2 members on {H1}; one is expected. {REINSTALL}"]


def test_a_mirrored_root_with_no_member_on_a_drive_and_not_degraded_is_refused():
    assert mirror_with(lambda sc: sc["drives"][H2]["partitions"][2].pop("content")) == [
        f"the root's array /dev/md2 has no member on {H2}, a drive of the array system, and isn't degraded. {REINSTALL}"
    ]


def test_a_mirrored_root_whose_volume_group_spans_another_drive_is_refused():
    pv = {"pv": dict(root_pv(), lvs=[dict(root_pv()["lvs"][0], extents=100)])}
    assert mirror_with(extra_drive({"content": pv}), add_x) == [
        f"the disks under / are {DEV_H1}, {DEV_H2}, /dev/sdc, not the drives of the array system ({H1}, {H2}). {REINSTALL}"
    ]


@pytest.mark.parametrize(
    "content",
    [
        {"fs": "xfs", "mount": "/"},
        {"luks": {"uuid": MIRROR_ROOT_LUKS, "content": {"luks": {"content": {"pv": root_pv() | {"pe_count": 10235}}}}}},
    ],
    ids=["a filesystem on the array", "two LUKS layers"],
)
def test_a_mirrored_root_that_isnt_a_logical_volume_on_its_array_is_refused(content):
    assert mirror_with(lambda sc: sc["arrays"]["2"].update(content=content)) == [
        f"the root isn't a logical volume on the array /dev/md2. {REINSTALL}"
    ]


def test_an_unencrypted_mirrored_root_is_read_as_one():
    def sc(s):
        s["arrays"]["2"]["content"] = {"pv": dict(root_pv(), lvs=[dict(root_pv()["lvs"][0], extents=10227)])}

    assert mirror_with(sc, lambda d: d["storage"]["system"].update(encrypted=False)) == []


def test_mirrored_boot_that_isnt_an_array_is_refused():
    def sc(s):
        del s["arrays"]["1"]
        s["drives"][H1]["partitions"][1]["content"] = {
            "fs": "ext4",
            "mount": "/boot",
            "uuid": "e0000000-0000-4000-8000-0000000000bb",
        }
        del s["drives"][H2]["partitions"][1]["content"]

    assert mirror_with(sc) == [
        f"/boot ({pnode(DEV_H1, 2)}) isn't a RAID1 array of one partition on each drive of the array system. {REINSTALL}"
    ]


def test_mirrored_boot_with_no_member_on_a_drive_is_refused():
    assert mirror_with(lambda sc: sc["drives"][H2]["partitions"][1].pop("content")) == [
        f"/boot (/dev/md1) isn't a RAID1 array of one partition on each drive of the array system. {REINSTALL}"
    ]


def test_mirrored_boot_not_in_fstab_is_refused():
    sc = mirrored()
    sc["fstab"] = [{"target": "/", "source": "/dev/mapper/system-root"}]
    assert errors(sc, no_vms()) == ["/boot is not in /etc/fstab: it can't be told from the drive's other partitions"]


def test_a_mirrored_system_drive_whose_table_isnt_gpt_is_refused():
    assert mirror_with(lambda sc: sc["drives"][H2].update(table="dos")) == [
        f"{DEV_H2} ({H2}) has a dos partition table, not GPT. {REINSTALL}"
    ]


def test_a_mirrored_system_drive_without_a_partition_table_is_refused():
    sc = edit(edit(mirrored(), f"sfdisk:{H2}", {"rc": 1, "stdout": ""}), "wipefs:sdb", wipefs())
    assert errors(sc, no_vms()) == [f"{DEV_H2} ({H2}) has no partition table, not GPT. {REINSTALL}"]


def test_a_mirrored_system_drive_without_a_bios_boot_or_efi_partition_is_refused():
    def sc(s):
        s["drives"][H2]["partitions"][0]["type"] = T_RAID
        s["drives"][H2]["partitions"][3]["type"] = LINUX

    assert mirror_with(sc) == [f"{DEV_H2} ({H2}) has no BIOS boot or EFI partition. {REINSTALL}"]


@pytest.mark.parametrize(
    "system, expected",
    [
        (
            {"boot_gib": 2},
            [f"/boot ({pnode(d, 2)}) is 1.00 GiB, not boot_gib 2. {REINSTALL}" for d in (DEV_H1, DEV_H2)],
        ),
        (
            {"root_gib": 50},
            [
                f"the root's partition ({pnode(d, 3)}) is 40.00 GiB, not root_gib 50. {REINSTALL}"
                for d in (DEV_H1, DEV_H2)
            ],
        ),
    ],
    ids=["boot", "root"],
)
def test_mirrored_boot_or_root_partitions_whose_size_isnt_the_declared_one_are_refused(system, expected):
    assert mirror_with(lambda sc: None, lambda d: d["storage"]["system"].update(system)) == expected


def test_a_mirrored_host_with_nothing_declared_beside_its_system_plans_nothing():
    result = plan(mirrored(), no_vms())
    assert (result["errors"], result["actions"], result["notes"]) == ([], [], [])


def test_a_mirrored_host_plans_nothing_whatever_the_kernel_calls_its_drives():
    sc = mirrored()
    sc["drives"][H1]["dev"], sc["drives"][H2]["dev"] = DEV_H2, DEV_H1
    assert actions(sc, no_vms()) == []


def test_the_plan_of_a_mirrored_host_protects_its_arrays_their_members_and_every_boot_partition():
    parts = [pnode(d, n) for d in (DEV_H1, DEV_H2) for n in (1, 2, 3, 4)]
    mapper = f"/dev/mapper/luks-{MIRROR_ROOT_LUKS}"
    assert plan(mirrored(), no_vms())["protected"] == sorted(
        parts + ["/dev/md0", "/dev/md1", "/dev/md2", mapper, "/dev/mapper/system-root"]
    )


@pytest.mark.parametrize(
    "key, signs, error",
    [
        (
            "wipefs:sda2",
            [("linux_raid_member", None), ("vfat", None)],
            f"{pnode(DEV_H1, 2)} carries several signatures (linux_raid_member, vfat), one of a kind the role keeps",
        ),
        (
            "wipefs:sda1",
            [("linux_raid_member", None), ("ext4", None)],
            f"{pnode(DEV_H1, 1)} carries several signatures (ext4, linux_raid_member), one of a kind the role keeps",
        ),
    ],
    ids=["a member of another array", "another filesystem"],
)
def test_only_a_member_of_the_array_mounted_at_boot_efi_may_carry_vfat_beside_its_superblock(key, signs, error):
    assert errors(edit(mirrored(), key, wipefs(*signs)), no_vms())[0].startswith(error)


def test_the_efi_arrays_members_carrying_vfat_are_refused_once_it_isnt_mounted_at_boot_efi():
    sc = mirrored()
    del sc["arrays"]["0"]["content"]["mount"]
    assert errors(sc, no_vms())[0].startswith(
        f"{pnode(DEV_H1, 1)} carries several signatures (linux_raid_member, vfat), one of a kind the role keeps"
    )


def test_an_efi_array_whose_partitions_arent_typed_esp_is_protected_as_mounted_at_boot_efi():
    sc = mirrored()
    for did in (H1, H2):
        sc["drives"][did]["partitions"][0]["type"] = T_RAID
    assert {"/dev/md0", pnode(DEV_H1, 1), pnode(DEV_H2, 1)} <= set(plan(sc, no_vms())["protected"])


def test_an_efi_array_with_its_superblock_at_the_start_and_not_mounted_is_protected_through_its_partitions():
    sc = mirrored()
    sc["arrays"]["0"]["metadata"] = "1.2"
    del sc["arrays"]["0"]["content"]["mount"]
    result = plan(sc, no_vms())
    assert (result["errors"], result["actions"]) == ([], [])
    assert "/dev/md0" in result["protected"]


# The kernel's partitions against the drive's table


def vms_built(**change):
    sc = built()
    sc["drives"][A]["partitions"][3].update(change)
    return sc


@pytest.mark.parametrize(
    "change, error",
    [
        (
            {"kernel_size": GIB},
            f"{A4} is 1.00 GiB in the kernel and 100.00 GiB in the partition table; run `partx -u {DEV_A}` or reboot, "
            "then run again",
        ),
        (
            {"kernel_start": 85987329},
            f"{A4} starts at byte {85987329 * 512} in the kernel and at byte {85987328 * 512} in the partition table; "
            f"run `partx -u {DEV_A}` or reboot, then run again",
        ),
        (
            {"disk_missing": True},
            f"{A4} is in the kernel but not in the partition table of {A}: a partition change didn't reach the kernel, "
            "or the reverse; reboot, then run again",
        ),
        (
            {"kernel_missing": True},
            f"partition 4 of {A} is in the partition table but not in the kernel; run `partx -u {DEV_A}` or reboot, then "
            "run again",
        ),
    ],
    ids=["size", "start", "not in the table", "not in the kernel"],
)
def test_a_partition_the_kernel_and_the_table_disagree_on_is_refused(change, error):
    assert error in errors(vms_built(**change))


def test_a_drive_of_4096_byte_sectors_is_read_in_its_own_sectors():
    sc = built()
    drive = sc["drives"][A]
    drive["sector"] = 4096
    for p in drive["partitions"]:
        p["start"], p["size"] = p["start"] // 8, p["size"] // 8
    assert actions(sc) == []
    drive["partitions"][3]["kernel_start"] = drive["partitions"][3]["start"] + 1
    start = drive["partitions"][3]["start"]
    assert errors(sc)[0].startswith(
        f"{A4} starts at byte {(start + 1) * 4096} in the kernel and at byte {start * 4096} in the partition table"
    )


# What each declared volume group finds on its device


def test_a_gpt_name_on_two_partitions_is_refused():
    sc = vms_built()
    sc["drives"][B]["content"] = None
    sc["drives"][B]["partitions"] = [{"n": 1, "start": 2048, "size": 2048, "name": "vms"}]
    assert errors(sc, with_vgs(declared(), vms={"on": A, "size_gib": 100, "encrypted": True})) == [
        f"the GPT name vms is on {A} partition 4 and {B} partition 1: rename or remove one by hand"
    ]


def test_a_gpt_name_on_two_partitions_of_one_system_drive_is_refused():
    sc = mirrored()
    for did, n, start in ((H1, 5, VMS_PART_START), (H1, 6, VMS_PART_START + 4096), (H2, 5, VMS_PART_START)):
        sc["drives"][did]["partitions"].append({"n": n, "start": start, "size": 2048, "type": T_RAID, "name": "vms"})
    assert errors(sc, mirror_declared()) == [
        f"the GPT name vms is on {H1} partition 5 and {H1} partition 6 and {H2} partition 5: rename or remove one by hand"
    ]


@pytest.mark.parametrize(
    "layer, expected",
    [
        ("luks", ["format_luks vms", "open_luks vms", "create_vg vms"]),
        ("pv", ["create_vg vms"]),
    ],
    ids=["after create_partition", "after format_luks"],
)
def test_a_run_interrupted_carries_on_from_the_layer_that_is_missing(layer, expected):
    sc = built()
    part = sc["drives"][A]["partitions"][3]
    if layer == "luks":
        part["content"] = None
    else:
        part["content"]["luks"]["content"] = None
    result = plan(sc)
    assert steps(result) == expected
    assert result["actions"][0]["device"] == (
        VMS_MAPPER if layer == "pv" else f"/dev/disk/by-partuuid/{uid(A, 4, 'part')}"
    )


@pytest.mark.parametrize(
    "drive, holds",
    [
        ({"content": {"fs": "ext4"}}, ["ext4"]),
        (
            {
                "partitions": [
                    {"n": 1, "start": 2048, "size": 2048, "name": "old", "content": {"fs": "ext4"}},
                    {"n": 2, "start": 4096, "size": 2048},
                ]
            },
            ["a gpt partition table", "partition 1 (old): ext4", "partition 2"],
        ),
        (
            {"partitions": [{"n": 1, "start": 2048, "size": 2048}], "table": "dos"},
            ["a dos partition table", "partition 1"],
        ),
    ],
    ids=["a filesystem", "a table and partitions", "a dos table"],
)
def test_a_drive_that_holds_something_its_whole_volume_group_needs_is_wiped_first_naming_what_it_holds(drive, holds):
    sc = host()
    sc["drives"][B].update(drive)
    result = plan(sc)
    assert [s for s in steps(result) if "vms" not in s] == [
        f"wipe_drive {B}",
        "format_luks data",
        "open_luks data",
        "create_vg data",
    ]
    assert result["actions"][0]["holds"] == holds
    assert result["actions"][0]["device"] == f"/dev/disk/by-id/{B}"


def test_a_drive_that_nothing_declares_is_wiped_naming_what_it_holds():
    sc = host()
    sc["drives"][B]["content"] = {"fs": "ext4"}
    result = plan(sc, with_vgs(declared()))
    assert steps(result) == [f"wipe_drive {B}"]
    assert result["actions"][0]["holds"] == ["ext4"]


def test_a_blank_drive_that_nothing_declares_is_left_alone():
    assert actions(decl=with_vgs(declared())) == []


def test_slices_on_a_blank_drive_other_than_the_system_drive_get_a_new_partition_table():
    decl = with_vgs(
        declared(),
        data={"on": B, "size_gib": 100, "encrypted": True},
        more={"on": B, "size_gib": 50, "encrypted": True},
    )
    result = plan(decl=decl)
    parts = [
        (a["vg"], a["number"], a["start"], a["new_table"])
        for a in result["actions"]
        if a["action"] == "create_partition"
    ]
    assert parts == [("data", 1, 2048, True), ("more", 2, 2048 + 100 * GIB // 512, False)]


@pytest.mark.parametrize(
    "drive, first",
    [
        ({"content": {"fs": "ext4"}}, [f"wipe_drive {B}"]),
        (
            {"partitions": [{"n": 1, "start": 2048, "size": 2048, "content": {"fs": "ext4"}}]},
            [f"delete_partition {B}:1"],
        ),
        ({"partitions": [{"n": 1, "start": 2048, "size": 2048}], "table": "dos"}, [f"wipe_drive {B}"]),
    ],
    ids=[
        "a filesystem on the drive: wiped, new table",
        "a gpt table: its stray partition deleted",
        "a dos table: wiped, new table",
    ],
)
def test_a_drive_for_slices_keeps_its_gpt_table_and_loses_anything_else(drive, first):
    sc = host()
    sc["drives"][B].update(drive)
    result = plan(sc, with_vgs(declared(), data={"on": B, "size_gib": 100, "encrypted": True}))
    assert steps(result) == first + ["create_partition data", "format_luks data", "open_luks data", "create_vg data"]
    assert result["actions"][1]["new_table"] == (first[0].startswith("wipe"))


def test_in_check_mode_a_closed_luks_volume_on_a_declared_device_is_a_note_and_nothing_is_planned_above_it():
    sc = built()
    sc["drives"][B]["content"]["luks"]["open"] = False
    result = plan(sc, declared(check_mode=True))
    assert (result["errors"], result["actions"]) == ([], [])
    assert result["notes"] == [
        f"data: the LUKS volume on {DEV_B} is closed; would open it; its contents are unknown until then"
    ]


def test_outside_check_mode_a_luks_volume_still_closed_after_prepare_is_refused():
    sc = built()
    sc["drives"][B]["content"]["luks"]["open"] = False
    assert errors(sc) == [
        f"data: the LUKS volume on {DEV_B} is still closed after prepare: open it by hand, or take data out of the host file"
    ]


@pytest.mark.parametrize(
    "label, data, expected",
    [
        ("data", {"on": B}, [f"erase_luks {DEV_B}", "create_vg data"]),
        (
            "old",
            {"on": B, "encrypted": True},
            [f"erase_luks {DEV_B}", "format_luks data", "open_luks data", "create_vg data"],
        ),
    ],
    ids=["the volume group unencrypted", "another label"],
)
def test_a_closed_luks_volume_the_run_doesnt_keep_is_erased_without_being_opened(label, data, expected):
    sc = built()
    sc["drives"][B]["content"]["luks"].update(open=False, label=label)
    result = plan(sc, declared(VMS_DECL, ("data", data)))
    assert result["notes"] == [
        f"data: the LUKS volume on {DEV_B} is closed and not kept; it is erased without being opened"
    ]
    assert steps(result) == expected


def open_twice(obs):
    """Opens the LUKS volume on B a second time, as a mapping named twice."""
    tree = json.loads(obs["commands"]["lsblk"]["stdout"])
    b = next(d for d in tree["blockdevices"] if d["name"] == DEV_B)
    b["children"].append(dict(b["children"][0], name="/dev/mapper/twice", children=[]))
    obs["commands"]["lsblk"]["stdout"] = json.dumps(tree)
    obs["commands"]["crypt-status:twice"] = obs["commands"][f"crypt-status:luks-{DATA_LUKS}"]
    obs["commands"]["wipefs:twice"] = {"rc": 0, "stdout": wipefs()}
    return obs


def test_a_luks_volume_open_twice_is_refused():
    obs = open_twice(render(built()))
    assert f"data: the LUKS volume on {DEV_B} is open twice ({DATA_MAPPER}, /dev/mapper/twice)" in errors(
        observation=obs
    )


def test_a_declared_physical_volume_only_the_unrestricted_view_shows_is_added_to_the_devices_file_first():
    sc = built()
    sc["drives"][B]["content"]["luks"]["content"]["pv"]["in_devices_file"] = False
    result = plan(sc)
    assert result["actions"] == [
        {"action": "add_to_devices_file", "target": DATA_MAPPER, "device": DATA_MAPPER, "devs": [DATA_MAPPER]}
    ]


def test_a_renamed_volume_group_is_removed_under_its_old_name_and_created_under_the_new_one():
    result = plan(
        built(),
        declared(("vms", {"on": A, "size_gib": 100, "encrypted": True}), ("store", {"on": B, "encrypted": True})),
    )
    assert steps(result) == [
        "retire_pool data",
        "remove_vg data",
        f"close_luks luks-{DATA_LUKS}",
        f"erase_luks {DEV_B}",
        "format_luks store",
        "open_luks store",
        "create_vg store",
    ]
    by = {a["action"]: a for a in result["actions"]}
    assert by["retire_pool"]["undefine"] is True
    assert by["remove_vg"]["vg_uuid"] == lvm_uid("data", "vg")
    assert by["erase_luks"] == {
        "action": "erase_luks",
        "target": DEV_B,
        "device": DEV_B,
        "uuid": DATA_LUKS,
        "label": "data",
        "keyfile": "data",
        "dev_type": "disk",
        "devs": [DEV_B],
    }
    assert by["format_luks"]["device"] == f"/dev/disk/by-id/{B}"


def test_a_declared_volume_group_spread_over_another_drive_is_made_again_on_its_own_device_saying_so():
    sc = built()
    sc["drives"][C] = {"dev": DEV_C, "size": 512 * GIB, "content": {"pv": {"vg": "data", "lvs": []}}}
    decl = declared()
    decl["hardware_drives"].append(C)
    result = plan(sc, decl)
    assert steps(result) == ["retire_pool data", "remove_vg data", f"wipe_drive {C}", "create_vg data"]
    assert result["notes"] == [
        f"data: the volume group also spans {DEV_C}, beyond {B}: it is removed with its volumes and made again on {B}"
    ]


def test_a_volume_group_inside_a_kept_luks_volume_under_another_name_is_made_anew_inside_it():
    sc = built()
    sc["drives"][B]["content"]["luks"]["content"]["pv"]["vg"] = "old"
    result = plan(sc)
    assert steps(result) == ["retire_pool old", "remove_vg old", "create_vg data"]
    assert result["actions"][-1]["device"] == DATA_MAPPER


def test_a_volume_group_moved_to_another_device_is_removed_where_it_was_and_created_where_it_goes():
    sc = built()
    sc["drives"][C] = {"dev": DEV_C, "size": 512 * GIB}
    decl = declared(("vms", {"on": A, "size_gib": 100, "encrypted": True}), ("data", {"on": C, "encrypted": True}))
    decl["hardware_drives"].append(C)
    assert actions(sc, decl) == [
        "retire_pool data",
        "remove_vg data",
        f"close_luks luks-{DATA_LUKS}",
        f"erase_luks {DEV_B}",
        f"wipe_drive {B}",
        "format_luks data",
        "open_luks data",
        "create_vg data",
    ]


@pytest.mark.parametrize(
    "sc, decl, expected",
    [
        (
            built,
            lambda: declared(("vms", {"on": A, "size_gib": 100, "encrypted": True}), ("data", {"on": B})),
            [
                "retire_pool data",
                "remove_vg data",
                f"close_luks luks-{DATA_LUKS}",
                f"erase_luks {DEV_B}",
                "create_vg data",
            ],
        ),
        (
            plain_built,
            declared,
            [
                "retire_pool data",
                "retire_pool vms",
                "remove_vg data",
                "remove_vg vms",
                f"delete_partition {A}:4",
                "create_partition vms",
                "format_luks data",
                "format_luks vms",
                "open_luks data",
                "open_luks vms",
                "create_vg data",
                "create_vg vms",
            ],
        ),
    ],
    ids=["to plain, whole drive", "to encrypted, whole drive and slice"],
)
def test_flipping_encryption_removes_from_the_luks_layer_up_and_on_a_slice_the_partition_too(sc, decl, expected):
    result = plan(sc(), decl())
    assert steps(result) == expected
    assert {a["undefine"] for a in result["actions"] if a["action"] == "retire_pool"} == {False}


def test_a_physical_volume_in_no_volume_group_is_what_a_new_one_replaces():
    sc = host()
    sc["drives"][B]["content"] = {"pv": {}}
    result = plan(sc, with_vgs(declared(), data={"on": B}))
    assert result["actions"] == [
        {
            "action": "create_vg",
            "target": "data",
            "vg": "data",
            "base": f"/dev/disk/by-id/{B}",
            "device": f"/dev/disk/by-id/{B}",
            "encrypted": False,
            "replaces": ["a physical volume in no volume group"],
            "devs": [DEV_B],
        }
    ]


def test_a_filesystem_on_a_kept_slice_partition_is_what_its_luks_volume_replaces():
    sc = vms_built(content={"fs": "ext4"})
    result = plan(sc)
    fmt = next(a for a in result["actions"] if a["action"] == "format_luks" and a["target"] == "vms")
    assert fmt["replaces"] == ["ext4"]
    assert fmt["devs"] == [A4]


# Data arrays

HDD_MD = "/dev/md127"
HDD_MAPPER = f"/dev/mapper/luks-{HDD_LUKS}"


def test_an_array_whose_members_disagree_is_refused_naming_each_superblock():
    sc = hdd_host()
    sc["drives"][C]["content"] = {"md": "hdd"}
    sc["arrays"] = {"hdd": {}}
    assert errors(sc, hdd_declared()) == [
        f"hdd: the members of the array hdd disagree: {DEV_C} {md_uid('hdd', 'md')}, {DEV_D} no superblock. "
        "Check them by hand (mdadm --examine)"
    ]


def test_an_array_found_on_other_drives_than_declared_is_refused():
    sc = hdd_built()
    sc["drives"]["ata-E"] = {"dev": "/dev/sde", "size": 1024 * GIB, "content": {"md": "hdd"}}
    decl = hdd_declared()
    decl["hardware_drives"].append("ata-E")
    assert errors(sc, decl) == [
        f"hdd: the array hdd is on {DEV_C}, {DEV_D}, /dev/sde, and the host file says {DEV_C}, {DEV_D}: changing an "
        "array's drives is done by hand"
    ]


def test_in_check_mode_an_array_not_assembled_is_a_note_and_nothing_is_planned_on_it():
    sc = hdd_built()
    del sc["arrays"]["hdd"]["dev"]
    result = plan(sc, dict(hdd_declared(), check_mode=True))
    assert (result["errors"], result["actions"]) == ([], [])
    assert result["notes"] == [
        "hdd: the array hdd is on its drives but not assembled; would assemble it; its contents are unknown until then"
    ]


def test_outside_check_mode_an_array_still_not_assembled_after_prepare_is_refused():
    sc = hdd_built()
    del sc["arrays"]["hdd"]["dev"]
    assert errors(sc, hdd_declared()) == [
        "hdd: the array hdd is on its drives but still not assembled after prepare: assemble it by hand "
        "(mdadm --assemble --scan)"
    ]


def test_a_degraded_array_holds_what_is_on_it_and_the_rest_of_the_host_is_still_planned():
    sc = hdd_built()
    sc["arrays"]["hdd"].update(degraded=1, rebuilding=[DEV_D])
    result = plan(sc, hdd_declared(vms={"on": A, "size_gib": 100, "encrypted": True}))
    assert result["errors"] == []
    assert result["notes"] == [
        f"hdd: the array hdd ({HDD_MD}) is degraded, recovering or misses a member (has {DEV_C}, {DEV_D}): nothing on "
        "it changes this run; replace the drive by hand or let the recovery finish, then run again"
    ]
    assert steps(result) == ["create_partition vms", "format_luks vms", "open_luks vms", "create_vg vms"]


def test_a_degraded_data_array_on_a_mirrored_host_doesnt_hold_the_system_array():
    sc = mirrored()
    sc["drives"]["ata-E"] = {"dev": "/dev/sde", "size": 1024 * GIB, "content": {"md": "hdd"}}
    sc["drives"]["ata-F"] = {"dev": "/dev/sdf", "size": 1024 * GIB, "content": {"md": "hdd"}}
    hdd = data_luks(label="hdd", uuid=HDD_LUKS, content={"pv": {"vg": "hdd", "lvs": []}})
    sc["arrays"]["hdd"] = {"dev": "/dev/md100", "degraded": 1, "content": hdd}
    decl = mirror_declared(
        ("vms", {"on": "system", "size_gib": 20, "encrypted": True}), ("hdd", {"on": "hdd", "encrypted": True})
    )
    decl["storage"]["arrays"]["hdd"] = {"raid": 1, "drives": ["ata-E", "ata-F"]}
    decl["hardware_drives"] += ["ata-E", "ata-F"]
    result = plan(sc, decl)
    assert result["errors"] == []
    assert result["notes"] == [
        "hdd: the array hdd (/dev/md100) is degraded, recovering or misses a member (has /dev/sde, /dev/sdf): "
        "nothing on it changes this run; replace the drive by hand or let the recovery finish, then run again"
    ]
    assert steps(result)[-1] == "create_vg vms"


def test_a_degraded_data_array_whose_removed_member_keeps_its_superblock_is_refused():
    sc = hdd_built()
    sc["arrays"]["hdd"].update(degraded=1, removed=[DEV_D])
    assert errors(sc, hdd_declared()) == [
        f"mdadm --detail of {HDD_MD} names {DEV_C}, and mdadm --examine --scan names {DEV_C}, {DEV_D}"
    ]


def test_after_a_reinstall_an_array_assembled_under_another_name_is_found_by_its_superblock_and_kept():
    sc = hdd_built()
    sc["arrays"]["hdd"].update(dev="/dev/md126", name="rescue:hdd")
    assert actions(sc, hdd_declared()) == []


def test_an_array_member_that_holds_something_else_is_wiped_and_another_array_on_it_stopped_first():
    sc = hdd_host()
    sc["drives"][C]["content"] = {"md": "old"}
    sc["drives"][D]["content"] = {"fs": "ext4"}
    sc["arrays"] = {"old": {"dev": "/dev/md5", "content": {"fs": "xfs"}}}
    result = plan(sc, hdd_declared())
    assert steps(result) == [
        "stop_array /dev/md5",
        f"wipe_drive {C}",
        f"wipe_drive {D}",
        "create_array hdd",
        "format_luks hdd",
        "open_luks hdd",
        "create_vg hdd",
    ]
    assert result["actions"][0] == {
        "action": "stop_array",
        "target": "/dev/md5",
        "uuid": md_uid("old", "md"),
        "md": "/dev/md5",
        "md_path": "/dev/disk/by-id/md-uuid-" + md_uid("old", "md"),
        "members": [DEV_C],
        "member_paths": [f"/dev/disk/by-id/{C}"],
        "devs": ["/dev/md5", DEV_C],
    }
    assert [line.split()[:2] for line in storage_erases(result["actions"])][0] == ["stop_array", "/dev/md5"]


def test_an_array_member_of_the_declared_array_is_never_wiped():
    sc = hdd_built()
    assert actions(sc, hdd_declared()) == []


def test_a_member_of_a_kept_array_that_also_carries_a_partition_table_is_refused_never_wiped():
    sc = hdd_built()
    sc["drives"][C]["table"] = "gpt"
    assert errors(sc, hdd_declared()) == [
        f"{name} is kept, and a removal would reach it; nothing was planned"
        for name in sorted([DEV_C, HDD_MD, HDD_MAPPER])
    ]


def test_an_undeclared_array_is_stopped_after_its_volume_group_and_luks_volume_and_its_drives_wiped():
    result = plan(hdd_built(), declared(hardware_drives=[A, B, C, D]))
    assert [s for s in steps(result) if not s.endswith(("vms", "data"))] == [
        "retire_pool hdd",
        "remove_vg hdd",
        f"close_luks luks-{HDD_LUKS}",
        f"erase_luks {HDD_MD}",
        f"stop_array {HDD_MD}",
        f"wipe_drive {C}",
        f"wipe_drive {D}",
    ]
    assert next(a for a in result["actions"] if a["action"] == "erase_luks")["dev_type"] == "raid1"


def test_an_array_not_assembled_and_not_declared_is_stopped_by_its_name():
    sc = hdd_built()
    del sc["arrays"]["hdd"]["dev"]
    result = plan(sc, with_vgs(declared(hardware_drives=[A, B, C, D])))
    assert steps(result) == ["stop_array host:hdd", f"wipe_drive {C}", f"wipe_drive {D}"]
    assert result["actions"][0]["md"] is None


def test_an_undeclared_array_over_two_partitions_of_one_drive_is_stopped_and_the_drive_wiped():
    sc = host()
    sc["drives"][B]["partitions"] = [
        {"n": 1, "start": 2048, "size": 2097152, "type": T_RAID, "content": {"md": "x"}},
        {"n": 2, "start": 2099200, "size": 2097152, "type": T_RAID, "content": {"md": "x"}},
    ]
    sc["arrays"] = {"x": {"dev": "/dev/md9", "content": {"fs": "ext4"}}}
    result = plan(sc, with_vgs(declared()))
    assert steps(result) == ["stop_array /dev/md9", f"wipe_drive {B}"]
    assert result["actions"][1]["devs"] == [DEV_B, pnode(DEV_B, 1), pnode(DEV_B, 2)]
    assert result["actions"][1]["partition_paths"] == [f"/dev/disk/by-partuuid/{uid(B, n, 'part')}" for n in (1, 2)]


def test_an_array_with_a_member_outside_hardware_drives_is_refused():
    sc = hdd_built()
    assert errors(sc, with_vgs(declared(hardware_drives=[A, B, C]))) == [
        f"the md array host:hdd has members outside hardware.drives ({DEV_D}): remove it by hand"
    ]


def test_an_encryption_flip_on_a_kept_array_recreates_what_is_above_it_and_keeps_the_array():
    decl = hdd_declared()
    decl["storage"]["volume_groups"]["hdd"] = {"on": "hdd"}
    result = plan(hdd_built(), decl)
    assert [s for s in steps(result) if not s.endswith(("vms", "data"))] == [
        "retire_pool hdd",
        "remove_vg hdd",
        f"close_luks luks-{HDD_LUKS}",
        f"erase_luks {HDD_MD}",
        "create_vg hdd",
    ]
    assert next(a for a in result["actions"] if a["action"] == "create_vg" and a["target"] == "hdd")["device"] == HDD_MD


def test_a_renamed_volume_group_on_a_kept_array_recreates_it_on_the_array():
    decl = hdd_declared()
    sc = hdd_built()
    sc["arrays"]["hdd"]["content"]["luks"]["label"] = "old"
    sc["arrays"]["hdd"]["content"]["luks"]["content"]["pv"]["vg"] = "old"
    result = plan(sc, decl)
    assert [s for s in steps(result) if not s.endswith(("vms", "data"))] == [
        "retire_pool old",
        "remove_vg old",
        f"close_luks luks-{HDD_LUKS}",
        f"erase_luks {HDD_MD}",
        "format_luks hdd",
        "open_luks hdd",
        "create_vg hdd",
    ]


# Removing what nothing declares

VMS_DECL = ("vms", {"on": A, "size_gib": 100, "encrypted": True})


def data_with(lvs, **pv):
    """built() with these logical volumes in data."""
    sc = built()
    sc["drives"][B]["content"]["luks"]["content"]["pv"].update(lvs=lvs, **pv)
    return sc


def test_an_undeclared_volume_group_on_the_system_drive_goes_from_the_pool_down_to_its_partition():
    result = plan(built(), declared(("data", {"on": B, "encrypted": True})))
    assert steps(result) == [
        "retire_pool vms",
        "remove_vg vms",
        f"close_luks luks-{VMS_LUKS}",
        f"erase_luks {A4}",
        f"delete_partition {A}:4",
    ]
    assert result["actions"][0] == {"action": "retire_pool", "target": "vms", "vg": "vms", "undefine": True, "devs": []}
    assert result["actions"][2] == {
        "action": "close_luks",
        "target": f"luks-{VMS_LUKS}",
        "mapper": f"luks-{VMS_LUKS}",
        "devs": [f"/dev/mapper/luks-{VMS_LUKS}"],
    }
    assert result["actions"][4] == {
        "action": "delete_partition",
        "target": f"{A}:4",
        "drive": A,
        "number": 4,
        "partuuid": uid(A, 4, "part"),
        "devs": [A4],
    }


def test_a_removal_interrupted_after_its_volume_group_carries_on_with_the_luks_volume_and_the_partition():
    sc = built()
    sc["drives"][A]["partitions"][3]["content"]["luks"]["content"] = None
    assert steps(plan(sc, declared(("data", {"on": B, "encrypted": True})))) == [
        f"close_luks luks-{VMS_LUKS}",
        f"erase_luks {pnode(DEV_A, 4)}",
        f"delete_partition {A}:4",
    ]


def test_an_undeclared_physical_volume_missing_from_the_devices_file_is_added_before_its_volume_group_is_removed():
    sc = data_with([], in_devices_file=False)
    assert actions(sc, declared(VMS_DECL))[:3] == [
        f"add_to_devices_file {DATA_MAPPER}",
        "retire_pool data",
        "remove_vg data",
    ]


def test_an_undeclared_partition_is_deleted_unless_something_on_it_is_mounted():
    sc = vms_built(content={"fs": "ext4"}, type=LINUX, name="")
    assert actions(sc, declared(("data", {"on": B, "encrypted": True}))) == [f"delete_partition {A}:4"]
    sc["drives"][A]["partitions"][3]["content"]["mount"] = "/srv"
    assert errors(sc, declared(("data", {"on": B, "encrypted": True}))) == [
        f"{A4} is mounted at /srv and would be removed: unmount it, or declare what holds it"
    ]


@pytest.mark.parametrize(
    "domains, lv, busy",
    [
        ({"web": [{"dev": "/dev/data/disk"}]}, {}, "VMs web"),
        ({"web": [{"pool": "data", "volume": "disk"}], "db": [{"dev": "/dev/mapper/data-disk"}]}, {}, "VMs db, web"),
        ({}, {}, "no VM references it"),
        (None, {}, "libvirt isn't running, so VMs are unknown"),
    ],
    ids=["a running VM", "VMs by pool and by path", "nothing known", "no libvirt"],
)
def test_a_volume_group_with_an_open_logical_volume_is_never_removed_naming_what_uses_it(domains, lv, busy):
    sc = data_with([dict({"name": "disk", "extents": 10, "open": True, "fs": "ext4"}, **lv)])
    sc["domains"] = domains
    assert errors(sc, declared(VMS_DECL)) == [
        f"the volume group data would be removed, and these logical volumes are open: /dev/data/disk ({busy}). Stop "
        "what uses them first; removing VMs is OpenTofu's"
    ]


def test_a_volume_group_with_a_mounted_logical_volume_is_never_removed():
    sc = data_with([{"name": "disk", "extents": 10, "open": True, "fs": "ext4", "mount": "/srv"}])
    assert errors(sc, declared(VMS_DECL)) == [
        "the volume group data would be removed, and these logical volumes are open: /dev/data/disk (mounted at /srv). "
        "Stop what uses them first; removing VMs is OpenTofu's",
        "/dev/mapper/data-disk is mounted at /srv and would be removed: unmount it, or declare what holds it",
    ]


def test_a_volume_group_whose_logical_volumes_only_stopped_vms_reference_is_removed():
    sc = data_with([{"name": "disk", "extents": 10}])
    sc["domains"] = {"web": [{"pool": "data", "volume": "disk"}]}
    assert actions(sc, declared(VMS_DECL))[:2] == ["retire_pool data", "remove_vg data"]


def test_a_volume_group_with_an_interrupted_pvmove_is_never_removed():
    sc = data_with([{"name": "[pvmove0]", "extents": 10, "attr": "p-C-ao----"}])
    assert errors(sc, declared(VMS_DECL)) == [
        "the volume group data has an interrupted pvmove ([pvmove0]) and would be removed: finish it with `pvmove` first"
    ]


def test_a_volume_group_with_a_physical_volume_outside_hardware_drives_is_never_changed():
    sc = built()
    sc["unlisted"] = {"usb-Z": {"dev": "/dev/sdz", "size": 8 * GIB, "content": {"pv": {"vg": "data"}}}}
    assert errors(sc, declared(VMS_DECL)) == [
        "the volume group data has physical volumes outside hardware.drives (/dev/sdz): it is never changed; move or "
        "remove it by hand"
    ]


def test_a_volume_group_outside_hardware_drives_is_left_alone_unless_the_host_file_declares_its_name():
    sc = host()
    sc["unlisted"] = {"usb-Z": {"dev": "/dev/sdz", "size": 8 * GIB, "content": {"pv": {"vg": "data"}}}}
    assert actions(sc, declared(VMS_DECL)) == [
        "create_partition vms",
        "format_luks vms",
        "open_luks vms",
        "create_vg vms",
    ]
    assert "a volume group named data is on /dev/sdz, outside hardware.drives" in errors(sc)


USB_LUKS = "c0000000-0000-4000-8000-0000000000ee"


@pytest.mark.parametrize(
    "luks",
    [{"content": {"pv": {"vg": "usb", "lvs": []}}}, {"open": False}],
    ids=["open, with a volume group inside", "closed"],
)
def test_a_luks_volume_on_a_drive_outside_hardware_drives_is_never_closed_or_erased(luks):
    sc = built()
    usb = data_luks(uuid=USB_LUKS, label="usb", **luks)
    sc["unlisted"] = {"usb-Z": {"dev": "/dev/sdz", "size": 8 * GIB, "content": usb}}
    assert actions(sc) == []


@pytest.mark.parametrize(
    "action",
    [
        {"action": "erase_luks", "target": "usb", "device": "/dev/sdz"},
        {"action": "erase_luks", "target": "usb", "device": f"/dev/disk/by-uuid/{USB_LUKS}"},
        {"action": "close_luks", "target": "usb", "mapper": f"luks-{USB_LUKS}"},
        {"action": "wipe_drive", "target": "usb-Z", "drive": "usb-Z"},
        {"action": "remove_vg", "target": "usb", "pvs": [f"/dev/mapper/luks-{USB_LUKS}"]},
    ],
    ids=["by kernel name", "by uuid", "by mapper", "by drive id", "below it"],
)
def test_the_invariant_refuses_an_action_that_reaches_a_drive_outside_hardware_drives(action):
    sc = built()
    usb = data_luks(uuid=USB_LUKS, label="usb", content={"pv": {"vg": "usb", "lvs": []}})
    sc["unlisted"] = {"usb-Z": {"dev": "/dev/sdz", "size": 8 * GIB, "content": usb}}
    obs = render(sc)
    assert off_drives(obs, declared(), {"actions": [action]}) != []
    assert off_drives(obs, declared(), {"actions": [{"action": "wipe_drive", "target": B, "drive": B}]}) == []


@pytest.mark.parametrize(
    "source, kept",
    [
        (f"UUID={DATA_LUKS}", VMS_DECL),
        (f"UUID={DATA_LUKS.upper()}", VMS_DECL),
        (f"/dev/disk/by-uuid/{DATA_LUKS}", VMS_DECL),
        (f"/dev/disk/by-uuid/{DATA_LUKS.upper()}", VMS_DECL),
        (f"/dev/disk/by-id/{B}", VMS_DECL),
        (DEV_B, VMS_DECL),
        (f"/dev/disk/by-id/{A}-part4", ("data", {"on": B, "encrypted": True})),
        (f"PARTUUID={uid(A, 4, 'part').upper()}", ("data", {"on": B, "encrypted": True})),
        (f"/dev/disk/by-partuuid/{uid(A, 4, 'part')}", ("data", {"on": B, "encrypted": True})),
        (A4, ("data", {"on": B, "encrypted": True})),
    ],
    ids=[
        "UUID=",
        "UUID= in upper case",
        "by-uuid",
        "by-uuid in upper case",
        "the drive by id",
        "the drive's kernel name",
        "the partition by id",
        "PARTUUID=",
        "by-partuuid",
        "the partition's kernel name",
    ],
)
def test_a_luks_volume_a_crypttab_line_outside_the_roles_block_names_is_never_erased(source, kept):
    sc = built()
    sc["crypttab"] += f"old {source} none luks\n"
    device = DEV_B if kept is VMS_DECL else A4
    assert errors(sc, declared(kept)) == [
        f'/etc/crypttab line "old {source} none luks" outside the storage role\'s block opens {device}, which the run '
        "would erase. If nothing needs that volume, delete the line on the host and run again: "
        "sed -i '/^old[[:space:]]/d' /etc/crypttab"
    ]


def test_the_crypttab_refusals_command_deletes_only_that_volumes_line(tmp_path):
    sc = built()
    sc["crypttab"] += f"old.vol UUID={DATA_LUKS} none luks\n"
    command = errors(sc, declared(VMS_DECL))[0].split("run again: ", 1)[1]
    crypttab = tmp_path / "crypttab"
    others = ["oldXvol UUID=a none luks", "old.vol2 UUID=b none luks", "# BEGIN storage role", "# END storage role"]
    crypttab.write_text("\n".join([others[0], f"old.vol UUID={DATA_LUKS} none luks", *others[1:]]) + "\n")
    subprocess.run(command.replace("/etc/crypttab", shlex.quote(str(crypttab))), shell=True, check=True)
    assert crypttab.read_text().splitlines() == others


def test_crypttab_lines_inside_the_roles_block_comments_and_short_lines_never_stop_an_erase():
    sc = built()
    sc["crypttab"] += (
        f"# BEGIN storage role\nluks-{DATA_LUKS} UUID={DATA_LUKS} /etc/luks/data.key luks\n# END storage role\n"
    )
    sc["crypttab"] += f"# old UUID={DATA_LUKS}\nlonely\n"
    assert f"erase_luks {DEV_B}" in actions(sc, declared(VMS_DECL))


@pytest.mark.parametrize(
    "label, keyfile",
    [("data", "data"), ("../x", None), ("x*", None), (None, None), ("vms", None)],
    ids=["a plain name", "a path", "a glob", "no label", "a declared encrypted volume group's"],
)
def test_an_erased_luks_volume_names_its_keyfile_only_by_a_plain_label_no_declared_volume_group_uses(label, keyfile):
    sc = built()
    sc["drives"][B]["content"]["luks"]["label"] = label
    result = plan(sc, declared(VMS_DECL))
    assert next(a for a in result["actions"] if a["action"] == "erase_luks")["keyfile"] == keyfile


def test_a_luks_header_inside_a_logical_volume_is_never_erased():
    obs = render(data_with([{"name": "guest", "extents": 10, "fs": "crypto_LUKS"}]))
    guest = "f0000000-0000-4000-8000-0000000000f1"
    obs["commands"]["wipefs:data-guest"] = {"rc": 0, "stdout": wipefs(("crypto_LUKS", guest))}
    dump = obs["commands"]["luks-dump:nvme1n1"]["stdout"].replace(DATA_LUKS, guest).replace("data", "guest")
    obs["commands"]["luks-dump:data-guest"] = {"rc": 0, "stdout": dump}
    assert actions(observation=obs) == []


def test_a_drive_whose_open_luks_volume_a_vm_uses_directly_is_never_wiped():
    sc = built()
    sc["domains"] = {"web": [{"dev": DATA_MAPPER}]}
    assert errors(sc, declared(VMS_DECL)) == [
        f"{DATA_MAPPER} is used by the VM web and would be removed. Stop what uses it first; removing VMs is OpenTofu's"
    ]


def test_a_vm_disk_named_by_any_path_is_resolved_by_lsblk():
    sc = built()
    sc["domains"] = {"web": [{"dev": f"/dev/disk/by-id/{B}", "resolves_to": DEV_B}]}
    assert errors(sc, declared(VMS_DECL)) == [
        f"{DEV_B} is used by the VM web and would be removed. Stop what uses it first; removing VMs is OpenTofu's"
    ]


def test_a_drive_a_vm_uses_whose_luks_header_would_be_erased_is_refused():
    sc = built()
    sc["domains"] = {"web": [{"dev": DEV_B}]}
    assert errors(sc, declared(VMS_DECL, ("data", {"on": B}))) == [
        f"{DEV_B} is used by the VM web and would be removed. Stop what uses it first; removing VMs is OpenTofu's"
    ]


def root_pv_elsewhere(kind):
    """A host with a PV of the root's volume group on a drive of the host file that declares nothing on it."""
    if kind == "one system drive":
        sc = host()
        sc["drives"][B]["content"] = {"pv": {"vg": "system"}}
        return sc, declared(VMS_DECL), B, DEV_B
    sc = mirrored()
    sc["drives"]["ata-X"] = {"dev": "/dev/sdc", "size": 1024 * GIB, "content": {"pv": {"vg": "system"}}}
    return sc, no_vms(mirror_declared(hardware_drives=[H1, H2, "ata-X"])), "ata-X", "/dev/sdc"


SYSTEM_KINDS = ["one system drive", "mirrored system"]


@pytest.mark.parametrize("kind", SYSTEM_KINDS)
def test_a_physical_volume_of_the_roots_volume_group_on_another_drive_is_never_wiped(kind):
    sc, decl, _, dev = root_pv_elsewhere(kind)
    assert errors(sc, decl) == [
        f"{dev} is protected (the root, /boot or the root's volume group), and a removal would reach it; nothing was "
        "planned"
    ]


@pytest.mark.parametrize("encrypted", [True, False], ids=["encrypted", "unencrypted"])
@pytest.mark.parametrize("kind", SYSTEM_KINDS)
def test_a_physical_volume_of_the_roots_volume_group_is_never_given_to_a_volume_group(kind, encrypted):
    sc, decl, did, dev = root_pv_elsewhere(kind)
    decl["storage"]["volume_groups"]["data"] = {"on": did, "encrypted": encrypted}
    assert errors(sc, decl) == [
        f"data: {dev} is protected (the root, /boot or the root's volume group): it is never changed; move it off by hand"
    ]


def test_a_partition_named_for_a_volume_group_that_the_roots_volume_group_uses_is_never_taken():
    sc = host()
    part = vms_part()
    part["content"]["luks"]["content"] = {"pv": {"vg": "system"}}
    sc["drives"][A]["partitions"].append(part)
    assert errors(sc) == [
        f"vms: {VMS_MAPPER} is protected (the root, /boot or the root's volume group): it is never changed; move it off "
        "by hand"
    ]


def test_a_mounted_filesystem_on_a_kept_partition_is_never_overwritten():
    sc = vms_built(content={"fs": "ext4", "mount": "/srv"})
    assert errors(sc) == [f"vms: {A4} is mounted at /srv and would be overwritten: unmount it, or move it off by hand"]


# Placing slices on a drive

VMS_START = 85987328
LAST_A = 512 * GIB // 512 - 34
VMS_MAPPER = f"/dev/mapper/luks-{VMS_LUKS}"


def vms(size_gib=100, **spec):
    return ("vms", {"on": A, "size_gib": size_gib, "encrypted": True, **spec})


def test_an_unsized_volume_group_on_the_system_drive_takes_the_rest_after_the_sized_slices():
    decl = with_vgs(declared(), vms={"on": A, "encrypted": True}, small={"on": A, "size_gib": 10, "encrypted": True})
    result = plan(decl=decl)
    parts = [
        (a["vg"], a["number"], a["start"], a["end"]) for a in result["actions"] if a["action"] == "create_partition"
    ]
    assert parts == [
        ("small", 4, VMS_START, VMS_START + 10 * GIB // 512 - 1),
        ("vms", 5, VMS_START + 10 * GIB // 512, LAST_A),
    ]


def test_a_new_slice_goes_in_the_first_free_space_that_fits():
    sc = vms_built()
    far = LAST_A - 10 * GIB // 512 + 1
    sc["drives"][A]["partitions"].append(
        {
            "n": 5,
            "start": far,
            "size": 10 * GIB // 512,
            "type": T_LUKS,
            "name": "small",
            "content": {"luks": {"label": "small", "content": {"pv": {"vg": "small"}}}},
        }
    )
    decl = declared(
        vms(),
        ("small", {"on": A, "size_gib": 10, "encrypted": True}),
        ("more", {"on": A, "size_gib": 10, "encrypted": True}),
    )
    result = plan(sc, decl)
    new = VMS_START + 100 * GIB // 512
    assert [(a["number"], a["start"], a["end"]) for a in result["actions"] if a["action"] == "create_partition"] == [
        (6, new, new + 10 * GIB // 512 - 1)
    ]


def test_slices_that_dont_fit_the_drives_free_space_are_refused():
    free = (LAST_A - VMS_START + 1) * 512
    assert errors(decl=declared(vms(1000))) == [
        f"the slice vms (1000.00 GiB) doesn't fit on {A}: its largest free space is {free / GIB:.2f} GiB"
    ]


@pytest.mark.parametrize("spare, fits", [(33, True), (32, False)], ids=["fits", "one sector short"])
def test_a_slice_on_a_blank_drive_ends_before_the_backup_gpt(spare, fits):
    sc = host()
    sc["drives"][B] = {"dev": DEV_B, "size": (2048 + 100 * GIB // 512 + spare) * 512}
    result = plan(sc, declared(VMS_DECL, ("data", {"on": B, "size_gib": 100, "encrypted": True})))
    assert ("create_partition data" in steps(result)) == fits
    assert result["errors"] == (
        [] if fits else [f"the slice data (100.00 GiB) doesn't fit on {B}: its largest free space is 100.00 GiB"]
    )


def test_an_unsized_slice_with_less_than_a_gib_left_is_refused():
    sc = host()
    sc["drives"][A]["size"] = 41 * GIB + 512 * MIB
    assert errors(sc, declared(("vms", {"on": A, "encrypted": True}))) == [
        f"the slice vms, which takes the rest of {A}, has less than 1 GiB left"
    ]


def test_a_sized_slice_added_beside_an_unsized_one_shrinks_the_unsized_one_to_make_room():
    sc = vms_built(size=LAST_A - VMS_START + 1)
    decl = with_vgs(declared(), vms={"on": A, "encrypted": True}, small={"on": A, "size_gib": 10, "encrypted": True})
    result = plan(sc, decl)
    small = (LAST_A + 1 - 10 * GIB // 512) // 2048 * 2048
    assert [
        (a["action"], a.get("direction"), a.get("end"))
        for a in result["actions"]
        if a.get("vg") == "vms" and a["action"].startswith("resize")
    ] == [
        ("resize_pv", "shrink", None),
        ("resize_luks", "shrink", None),
        ("resize_partition", "shrink", small - 1),
    ]
    assert [(a["start"], a["end"]) for a in result["actions"] if a["action"] == "create_partition"] == [
        (small, small + 10 * GIB // 512 - 1)
    ]


def test_a_sized_slice_that_doesnt_fit_even_after_shrinking_the_unsized_one_is_refused():
    sc = vms_built(size=LAST_A - VMS_START + 1)
    decl = with_vgs(declared(), vms={"on": A, "encrypted": True}, big={"on": A, "size_gib": 470, "encrypted": True})
    assert errors(sc, decl) == [f"the slice big (470.00 GiB) doesn't fit on {A}: its largest free space is 0.00 GiB"]


def test_an_unsized_slice_within_a_mib_of_the_drives_end_is_left_as_it_is():
    sc = vms_built(size=LAST_A - VMS_START + 1 - 100)
    assert actions(sc, declared(("vms", {"on": A, "encrypted": True}), ("data", {"on": B, "encrypted": True}))) == []


def small_after_vms(**small):
    sc = built()
    part = {"n": 5, "start": VMS_START + 100 * GIB // 512, "size": 10 * GIB // 512, "type": T_LUKS, "name": "small"}
    part["content"] = {"luks": {"label": "small", "content": {"pv": {"vg": "small"}}}}
    part.update(small)
    sc["drives"][A]["partitions"].append(part)
    return sc


@pytest.mark.parametrize(
    "small, decl, name",
    [
        ({}, {"small": {"on": A, "size_gib": 10, "encrypted": True}}, " (small)"),
        ({"type": LINUX, "name": "", "content": {"pv": {"vg": "system"}}}, {}, ""),
        (
            {"start": VMS_START + 200 * GIB // 512 - 1},
            {"small": {"on": A, "size_gib": 10, "encrypted": True}},
            " (small)",
        ),
    ],
    ids=["a declared slice", "a protected partition", "one starting at the grown slice's last sector"],
)
def test_a_grow_is_refused_when_the_next_partition_is_in_the_way_naming_it(small, decl, name):
    d = declared(vms(200), ("data", {"on": B, "encrypted": True}), *decl.items())
    assert errors(small_after_vms(**small), d) == [
        f"the slice vms can't grow to 200.00 GiB on {A}: partition 5{name} is in the way"
    ]


# Resizing what is kept: shrinks top down, grows bottom up


def resizes(result):
    return [a for a in result["actions"] if a["action"].startswith(("resize_", "pvmove", "resume_"))]


def test_a_larger_size_gib_grows_the_partition_then_the_luks_volume_then_the_physical_volume():
    result = plan(built(), declared(vms(200), ("data", {"on": B, "encrypted": True})))
    assert result["errors"] == []
    assert result["actions"] == [
        {
            "action": "resize_partition",
            "target": "vms",
            "vg": "vms",
            "drive": A,
            "number": 4,
            "partuuid": uid(A, 4, "part"),
            "start": VMS_START,
            "end": VMS_START + 200 * GIB // 512 - 1,
            "sector": 512,
            "name": "vms",
            "typecode": "8309",
            "mapper": f"luks-{VMS_LUKS}",
            "pv": VMS_MAPPER,
            "devs": [A4],
            "direction": "grow",
            "upper_bytes": 0,
        },
        {
            "action": "resize_luks",
            "target": "vms",
            "vg": "vms",
            "mapper": f"luks-{VMS_LUKS}",
            "direction": "grow",
            "size": None,
            "devs": [VMS_MAPPER],
        },
        {
            "action": "resize_pv",
            "target": "vms",
            "vg": "vms",
            "pv": VMS_MAPPER,
            "direction": "grow",
            "size": None,
            "devs": [VMS_MAPPER],
        },
    ]


@pytest.mark.parametrize(
    "luks, pv, expected",
    [
        ({"size": 100 * GIB - 16 * MIB}, {}, ["resize_luks grow", "resize_pv grow"]),
        ({}, {"dev_size": 100 * GIB - 16 * MIB}, ["resize_pv grow"]),
    ],
    ids=["after the partition", "after the LUKS volume"],
)
def test_a_grow_interrupted_carries_on_from_the_layer_that_is_short(luks, pv, expected):
    sc = vms_built(size=200 * GIB // 512)
    sc["drives"][A]["partitions"][3]["content"]["luks"].update(luks)
    sc["drives"][A]["partitions"][3]["content"]["luks"]["content"]["pv"].update(pv)
    result = plan(sc, declared(vms(200), ("data", {"on": B, "encrypted": True})))
    assert [f"{a['action']} {a['direction']}" for a in result["actions"]] == expected


def vms_lvs(lvs, **pv):
    sc = built()
    sc["drives"][A]["partitions"][3]["content"]["luks"]["content"]["pv"].update(lvs=lvs, **pv)
    return sc


SHRUNK = declared(vms(50), ("data", {"on": B, "encrypted": True}))
L_T = 50 * GIB - 16 * MIB


def test_a_smaller_size_gib_moves_the_data_off_the_end_then_shrinks_the_physical_volume_luks_volume_and_partition():
    lvs = [
        {"name": "a", "extents": 1000, "segments": [[0, 1000]]},
        {"name": "c", "extents": 1000, "segments": [[12000, 1000]]},
        {"name": "b", "extents": 1000, "segments": [[20000, 1000]]},
    ]
    result = plan(vms_lvs(lvs), SHRUNK)
    assert [(a["action"], a.get("source"), a.get("dest"), a.get("size")) for a in result["actions"]] == [
        ("pvmove", "12795-12999", ["1000-1204"], None),
        ("pvmove", "20000-20999", ["1205-2204"], None),
        ("resize_pv", None, None, L_T),
        ("resize_luks", None, None, L_T // 512),
        ("resize_partition", None, None, None),
    ]
    part = result["actions"][-1]
    assert (part["direction"], part["end"], part["upper_bytes"]) == (
        "shrink",
        VMS_START + 50 * GIB // 512 - 1,
        50 * GIB,
    )
    assert result["actions"][0] == {
        "action": "pvmove",
        "target": "vms",
        "vg": "vms",
        "pv": VMS_MAPPER,
        "direction": "shrink",
        "source": "12795-12999",
        "dest": ["1000-1204"],
        "devs": [VMS_MAPPER],
    }


def test_a_move_spreads_over_several_free_ranges():
    lvs = [
        {"name": "a", "extents": 10, "segments": [[0, 10]]},
        {"name": "c", "extents": 10, "segments": [[20, 10]]},
        {"name": "b", "extents": 30, "segments": [[20000, 30]]},
    ]
    result = plan(vms_lvs(lvs), SHRUNK)
    assert [(a["source"], a["dest"]) for a in result["actions"] if a["action"] == "pvmove"] == [
        ("20000-20029", ["10-19", "30-49"])
    ]


def test_an_unencrypted_slice_shrinks_its_physical_volume_and_partition():
    result = plan(plain_built(), with_vgs(declared(), vms={"on": A, "size_gib": 50}, data={"on": B}))
    n_t = (50 * GIB - MIB) // EXTENT
    assert [
        (a["action"], a["size"] if a["action"] == "resize_pv" else a["upper_bytes"]) for a in result["actions"]
    ] == [
        ("resize_pv", 50 * GIB),
        ("resize_partition", MIB + n_t * EXTENT),
    ]
    assert result["actions"][1]["mapper"] is None and result["actions"][1]["typecode"] == "8e00"


@pytest.mark.parametrize(
    "luks, pv, expected",
    [
        ({}, {"pe_count": (L_T - MIB) // EXTENT}, ["resize_luks", "resize_partition"]),
        ({"size": L_T}, {"pe_count": (L_T - MIB) // EXTENT}, ["resize_partition"]),
    ],
    ids=["after the physical volume", "after the LUKS volume"],
)
def test_a_shrink_interrupted_carries_on_from_there(luks, pv, expected):
    sc = vms_lvs([{"name": "a", "extents": 1000}], **pv)
    sc["drives"][A]["partitions"][3]["content"]["luks"].update(luks)
    assert [a["action"] for a in plan(sc, SHRUNK)["actions"]] == expected


def test_a_shrink_is_refused_while_a_logical_volume_is_open_naming_the_vms_that_use_it():
    sc = vms_lvs([{"name": "disk", "extents": 1000, "open": True}])
    sc["domains"] = {"web": [{"pool": "vms", "volume": "disk"}], "db": [{"dev": "/dev/vms/disk"}], "idle": []}
    assert errors(sc, SHRUNK) == [
        "the volume group vms would be shrunk, and these logical volumes are open: /dev/vms/disk (VMs db, web). Stop "
        "what uses them first; removing VMs is OpenTofu's"
    ]


def test_a_shrink_below_what_the_logical_volumes_take_is_refused():
    assert errors(vms_lvs([{"name": "big", "extents": 20000}]), SHRUNK) == [
        "vms: its logical volumes take 78.12 GiB, more than a 50.00 GiB slice holds"
    ]


def test_an_interrupted_pvmove_is_resumed_first_and_nothing_else_is_planned_for_its_volume_group():
    lvs = [
        {"name": "a", "extents": 1000, "segments": [[20000, 1000]]},
        {"name": "[pvmove0]", "extents": 1000, "segments": [[1000, 1000]], "attr": "p-C-ao----"},
    ]
    result = plan(vms_lvs(lvs), SHRUNK)
    assert result["actions"] == [{"action": "resume_pvmove", "target": "vms", "vg": "vms", "devs": []}]
    assert result["notes"] == ["vms: a pvmove was interrupted; it is resumed, and the next run plans the rest"]


def test_a_luks_volume_larger_than_its_device_allows_is_refused():
    sc = vms_built()
    sc["drives"][A]["partitions"][3]["content"]["luks"]["size"] = 100 * GIB
    sc["drives"][A]["partitions"][3]["content"]["luks"]["content"]["pv"]["dev_size"] = 100 * GIB - 16 * MIB
    assert errors(sc) == [f"vms: the LUKS volume {VMS_MAPPER} is larger than its device allows; check it by hand"]


def test_a_physical_volume_larger_than_its_device_is_refused():
    assert errors(vms_lvs([], pe_count=30000)) == [
        f"vms: the physical volume {VMS_MAPPER} is larger than its device; check it by hand"
    ]


@pytest.mark.parametrize(
    "sc, decl, mapper",
    [
        (lambda: built(), declared, DATA_MAPPER),
        (lambda: hdd_built(), hdd_declared, HDD_MAPPER),
    ],
    ids=["a whole drive", "an array"],
)
def test_a_luks_volume_smaller_than_its_whole_device_grows_with_its_physical_volume(sc, decl, mapper):
    s = sc()
    content = s["drives"][B]["content"] if mapper == DATA_MAPPER else s["arrays"]["hdd"]["content"]
    content["luks"]["size"] = 256 * GIB
    result = plan(s, decl())
    assert [(a["action"], a["direction"], a["devs"]) for a in result["actions"]] == [
        ("resize_luks", "grow", [mapper]),
        ("resize_pv", "grow", [mapper]),
    ]


def test_a_luks_volume_short_of_its_device_by_less_than_a_luks_sector_is_left_as_it_is():
    sc = vms_built()
    lk = sc["drives"][A]["partitions"][3]["content"]["luks"]
    lk["size"] = lk["content"]["pv"]["dev_size"] = 100 * GIB - 16 * MIB - 512
    assert actions(sc) == []


def test_a_slice_whose_volume_group_is_made_anew_still_takes_its_size():
    sc = vms_built()
    sc["drives"][A]["partitions"][3]["content"]["luks"]["content"] = None
    result = plan(sc, SHRUNK)
    assert steps(result) == ["resize_luks vms", "resize_partition vms", "create_vg vms"]
    assert result["actions"][-1]["device"] == VMS_MAPPER and result["actions"][-1]["devs"] == [VMS_MAPPER]


# Volume groups on the system array

VMS_PART_START = 86511616
LAST_H = 1024 * GIB // 512 - 34
REPLACE = "docs/procedures/replace-a-mirrored-drive.md"


def mirror_vms(size_gib=20, **spec):
    return mirror_declared(("vms", {"on": "system", "size_gib": size_gib, "encrypted": True, **spec}))


def test_a_mirrored_host_fresh_from_the_install_gets_vms_as_a_partition_on_each_drive_an_array_luks_and_a_volume_group():
    result = plan(mirrored(), mirror_declared())
    assert steps(result) == [
        "create_partition vms",
        "create_partition vms",
        "create_array vms",
        "format_luks vms",
        "open_luks vms",
        "create_vg vms",
    ]
    parts = [a for a in result["actions"] if a["action"] == "create_partition"]
    end = VMS_PART_START + 20 * GIB // 512 - 1
    assert [
        (a["drive"], a["drive_dev"], a["number"], a["start"], a["end"], a["typecode"], a["new_table"]) for a in parts
    ] == [
        (H1, DEV_H1, 5, VMS_PART_START, end, "fd00", False),
        (H2, DEV_H2, 5, VMS_PART_START, end, "fd00", False),
    ]
    array = result["actions"][2]
    assert array["members"] == [f"/dev/disk/by-partuuid/{a['partuuid']}" for a in parts]
    assert result["actions"][3]["device"] == "/dev/disk/by-id/md-uuid-" + array["uuid"]


def test_without_size_gib_the_mirror_takes_the_rest_of_the_smaller_drive():
    sc = mirrored()
    sc["drives"][H2]["size"] = 512 * GIB
    result = plan(sc, mirror_declared(("vms", {"on": "system", "encrypted": True})))
    assert {(a["start"], a["end"]) for a in result["actions"] if a["action"] == "create_partition"} == {
        (VMS_PART_START, 512 * GIB // 512 - 34)
    }


def test_a_new_mirror_goes_in_the_first_free_space_on_every_system_drive():
    sc = mirrored()
    far = VMS_PART_START + 30 * GIB // 512
    for did in (H1, H2):
        sc["drives"][did]["partitions"].append({"n": 6, "start": far, "size": LAST_H - far + 1, "type": BIOS})
    result = plan(sc, mirror_declared())
    assert {(a["number"], a["start"]) for a in result["actions"] if a["action"] == "create_partition"} == {
        (5, VMS_PART_START)
    }
    assert errors(sc, mirror_vms(40)) == [
        "the volume group vms (40.00 GiB) doesn't fit on the array system: its largest free space is 30.00 GiB"
    ]
    assert errors(sc, mirror_declared(("vms", {"on": "system", "encrypted": True}))) == [
        "the volume group vms, which takes the rest of the array system, has less than 1 GiB left"
    ]


def test_a_reinstalled_mirrored_host_keeps_a_vms_mirror_it_finds():
    sc = mirror_built()
    sc["arrays"]["vms"].update(name="rescue:vms", dev="/dev/md126")
    assert actions(sc, mirror_declared()) == []


@pytest.mark.parametrize(
    "decl, error",
    [
        (
            mirror_vms(2000),
            "the volume group vms (2000.00 GiB) doesn't fit on the array system: its largest free space is "
            f"{(LAST_H - VMS_PART_START + 1) * 512 / GIB:.2f} GiB",
        ),
    ],
    ids=["too big"],
)
def test_a_mirror_that_doesnt_fit_the_system_drives_is_refused(decl, error):
    assert errors(mirrored(), decl) == [error]


def test_an_unsized_mirror_with_less_than_a_gib_left_is_refused():
    sc = mirrored()
    for did in (H1, H2):
        sc["drives"][did]["size"] = VMS_PART_START * 512 + 512 * MIB
    assert errors(sc, mirror_declared(("vms", {"on": "system", "encrypted": True}))) == [
        "the volume group vms, which takes the rest of the array system, has less than 1 GiB left"
    ]


def test_system_drives_of_different_sector_sizes_are_refused_a_mirror():
    sc = mirrored()
    sc["drives"][H2]["sector"] = 4096
    for p in sc["drives"][H2]["partitions"]:
        p["start"], p["size"] = p["start"] // 8, p["size"] // 8
    assert errors(sc, mirror_declared()) == [
        "the drives of the array system have different sector sizes (512, 4096): mirror drives alike"
    ]


@pytest.mark.parametrize(
    "decl, asked",
    [
        (mirror_vms(30), "30.00 GiB"),
        (
            mirror_declared(("vms", {"on": "system", "encrypted": True})),
            f"the rest of the drives ({(LAST_H - VMS_PART_START + 1) * 512 / GIB:.2f} GiB)",
        ),
    ],
    ids=["size_gib", "the rest"],
)
def test_a_size_change_on_the_system_array_is_refused_naming_the_way_round_it(decl, asked):
    assert errors(mirror_built(), decl) == [
        f"vms: a volume group on the system array can't change size: its partitions are 20.00 GiB, and the host file "
        f"asks for {asked}. Take vms out of the host file and run, then put it back with the new size and run again; "
        "its volumes are lost"
    ]


def test_an_unsized_mirror_up_to_a_kept_partition_after_it_keeps_its_size():
    sc = mirror_built()
    for did in (H1, H2):
        sc["drives"][did]["partitions"].append(
            {"n": 6, "start": VMS_PART_START + 20 * GIB // 512, "size": 2048, "type": BIOS}
        )
    decl = mirror_declared(("vms", {"on": "system", "encrypted": True}))
    assert errors(sc, decl) == []


def test_a_volume_group_taken_off_the_system_array_is_removed_from_both_drives():
    assert actions(mirror_built(), no_vms()) == [
        "retire_pool vms",
        "remove_vg vms",
        f"close_luks luks-{VMS_LUKS}",
        "erase_luks /dev/md127",
        "stop_array /dev/md127",
        f"delete_partition {H1}:5",
        f"delete_partition {H2}:5",
    ]


def test_removing_a_mirror_is_refused_while_a_vm_uses_one_of_its_volumes():
    sc = mirror_built()
    sc["arrays"]["vms"]["content"]["luks"]["content"]["pv"]["lvs"] = [{"name": "disk", "extents": 10, "open": True}]
    sc["domains"] = {"web": [{"pool": "vms", "volume": "disk"}]}
    assert errors(sc, no_vms()) == [
        "the volume group vms would be removed, and these logical volumes are open: /dev/vms/disk (VMs web). Stop what "
        "uses them first; removing VMs is OpenTofu's"
    ]


def test_an_encryption_flip_on_the_system_array_recreates_what_is_above_its_mirror():
    decl = mirror_declared(("vms", {"on": "system", "size_gib": 20}))
    assert actions(mirror_built(), decl) == [
        "retire_pool vms",
        "remove_vg vms",
        f"close_luks luks-{VMS_LUKS}",
        "erase_luks /dev/md127",
        "create_vg vms",
    ]


def test_a_mirror_on_its_partitions_but_not_assembled_is_a_note_in_check_mode_and_refused_outside_it():
    sc = mirror_built()
    del sc["arrays"]["vms"]["dev"]
    result = plan(sc, mirror_declared(check_mode=True))
    assert (result["errors"], result["actions"]) == ([], [])
    assert result["notes"] == [
        "vms: the array vms is on its partitions but not assembled; would assemble it; its contents are unknown until then"
    ]
    assert errors(sc, mirror_declared()) == [
        "vms: the array vms is on its partitions but still not assembled after prepare: assemble it by hand "
        "(mdadm --assemble --scan)"
    ]


def half_vms(content):
    """mirrored() with a partition named vms on H1 only, holding content."""
    sc = mirrored()
    part = {"n": 5, "start": VMS_PART_START, "size": 20 * GIB // 512, "type": T_RAID, "name": "vms"}
    if content:
        part["content"] = content
    sc["drives"][H1]["partitions"].append(part)
    return sc


def test_a_partition_named_vms_on_one_drive_only_holding_nothing_is_replaced_on_both():
    result = plan(half_vms(None), mirror_declared())
    assert result["notes"] == [
        f"vms: the partitions named vms ({H1} partition 5: nothing) aren't one mirror on every drive of the array system, "
        "and nothing is on them; they are deleted and made again"
    ]
    assert steps(result)[:3] == [f"delete_partition {H1}:5", "create_partition vms", "create_partition vms"]


@pytest.mark.parametrize(
    "content, type_, what",
    [
        ({"md": "vms"}, T_RAID, "the md superblock of host:vms"),
        ({"luks": {"label": "vms", "open": False}}, T_RAID, "a LUKS header labelled vms"),
        ({"luks": {"label": None, "open": False}}, T_RAID, "a LUKS header with no label"),
        ({"fs": "ext4"}, LINUX, "ext4"),
    ],
    ids=["a superblock", "a LUKS header", "an unlabelled LUKS header", "another type code with a filesystem"],
)
def test_the_surviving_half_of_a_mirror_is_refused_not_deleted(content, type_, what):
    sc = half_vms(content)
    sc["drives"][H1]["partitions"][4]["type"] = type_
    if "md" in content:
        sc["arrays"]["vms"] = {}
    assert errors(sc, mirror_declared()) == [
        f"vms: the partitions named vms aren't one mirror on every drive of the array system, and they hold something: "
        f"{H1} partition 5: {what}; {H2}: no partition named vms. Nothing on them is deleted: check them by hand, or "
        "take vms out of the host file to have them removed"
    ]


def vms_on_third_partition(sc):
    sc["drives"][H1]["partitions"].append(
        {"n": 6, "start": VMS_PART_START + 20 * GIB // 512, "size": 20 * GIB // 512, "type": T_RAID, "name": "spare"}
    )
    sc["drives"][H1]["partitions"][-1]["content"] = {"md": "vms"}
    return sc


def vms_typed_linux(sc):
    for did in (H1, H2):
        sc["drives"][did]["partitions"][4]["type"] = LINUX
    return sc


@pytest.mark.parametrize(
    "change", [vms_on_third_partition, vms_typed_linux], ids=["a third member", "another type code"]
)
def test_a_mirror_that_isnt_exactly_its_two_raid_partitions_is_refused_not_kept(change):
    assert errors(change(mirror_built()), mirror_declared()) == [
        f"vms: the partitions named vms aren't one mirror on every drive of the array system, and they hold something: "
        f"{H1} partition 5: the md superblock of host:vms; {H2} partition 5: the md superblock of host:vms. Nothing "
        "on them is deleted: check them by hand, or take vms out of the host file to have them removed"
    ]


def open_on(observation, dev):
    """The observation with a device-mapper device lsblk shows open on dev, and no signature under it."""
    tree = json.loads(observation["commands"]["lsblk"]["stdout"])

    def walk(n):
        if n["name"] == dev:
            n["children"] = [
                dict(name="/dev/mapper/lin", type="dm", size=1, pkname=dev, start=None, mountpoints=[None])
            ]
            n["children"][0]["log-sec"] = 512
        for c in n.get("children") or []:
            walk(c)

    for n in tree["blockdevices"]:
        walk(n)
    observation["commands"]["lsblk"]["stdout"] = json.dumps(tree)
    return observation


@pytest.mark.parametrize(
    "observation, what",
    [
        (
            lambda: render(edit(half_vms(None), "wipefs:sda5", wipefs(("xfs", None), ("ext4", None)))),
            "mixed signatures (ext4, xfs)",
        ),
        (lambda: open_on(render(half_vms(None)), pnode(DEV_H1, 5)), "something open on it"),
    ],
    ids=["mixed signatures", "a mapping open on it"],
)
def test_the_surviving_half_of_a_mirror_with_mixed_signatures_or_a_mapping_open_on_it_is_refused(observation, what):
    assert errors(observation=observation(), decl=mirror_declared()) == [
        f"vms: the partitions named vms aren't one mirror on every drive of the array system, and they hold something: "
        f"{H1} partition 5: {what}; {H2}: no partition named vms. Nothing on them is deleted: check them by hand, or "
        "take vms out of the host file to have them removed"
    ]


def test_taking_the_volume_group_out_of_the_host_file_removes_its_surviving_half():
    sc = half_vms({"md": "vms"})
    sc["arrays"]["vms"] = {}
    assert actions(sc, no_vms()) == ["stop_array host:vms", f"delete_partition {H1}:5"]


# While the system array isn't whole


def gone(sc):
    """A mirrored host with H2 gone: every array runs degraded on H1."""
    del sc["drives"][H2]
    for a in sc["arrays"].values():
        a["degraded"] = 1
    for k in ("resolve", "sfdisk", "md-member"):
        edit(sc, f"{k}:{H2}", {"rc": 1, "stdout": ""})
    return sc


def held_note(*why):
    return (
        f"the system array system isn't whole: {'; '.join(why)}. Nothing on its drives changes this run: replace the "
        f"drive with {REPLACE}, or let the recovery finish, then run again"
    )


def degraded(name, md, has):
    return f"{name} ({md}) is degraded, recovering or misses a member (has {has})"


GONE_WHY = [
    f"the drive {H2} isn't on the host",
    degraded("rescue:0", "/dev/md0", pnode(DEV_H1, 1)),
    degraded("rescue:1", "/dev/md1", pnode(DEV_H1, 2)),
    degraded("host:vms", "/dev/md127", pnode(DEV_H1, 5)),
    degraded("rescue:2", "/dev/md2", pnode(DEV_H1, 3)),
]


def held_refusal(*what):
    return (
        f"the system array system isn't whole, so its drives don't change this run, and the plan would change them "
        f"({', '.join(what)}): make it whole first with {REPLACE}, then run again"
    )


@pytest.mark.parametrize(
    "decl",
    [mirror_declared, lambda: mirror_declared(("vms", {"on": "system", "encrypted": True}))],
    ids=["as declared", "taking the rest, the smaller drive missing"],
)
def test_nothing_asked_on_the_system_drives_while_a_drive_is_gone_is_a_note_not_a_refusal(decl):
    result = plan(gone(mirror_built()), decl())
    assert (result["errors"], result["actions"], result["notes"]) == ([], [], [held_note(*GONE_WHY)])


def test_the_other_drives_are_still_planned_while_the_system_array_isnt_whole():
    sc = gone(mirror_built())
    sc["drives"][B] = {"dev": DEV_B, "size": 512 * GIB}
    decl = mirror_declared()
    decl["storage"]["volume_groups"]["data"] = {"on": B, "encrypted": True}
    decl["hardware_drives"].append(B)
    assert actions(sc, decl) == ["format_luks data", "open_luks data", "create_vg data"]


@pytest.mark.parametrize(
    "sc, decl, what",
    [
        (
            mirrored,
            mirror_declared,
            ["create_partition vms", "create_array vms", "format_luks vms", "open_luks vms", "create_vg vms"],
        ),
        (
            mirror_built,
            no_vms,
            [
                "remove_vg vms",
                f"close_luks luks-{VMS_LUKS}",
                "erase_luks /dev/md127",
                "stop_array /dev/md127",
                f"delete_partition {H1}:5",
            ],
        ),
        (mirror_built, lambda: mirror_vms(30), ["vms from 20.00 GiB to 30.00 GiB"]),
        (mirror_built, lambda: mirror_declared(("vms", {"on": "system", "size_gib": 20})), ["vms unencrypted"]),
    ],
    ids=["added", "removed", "resized", "decrypted"],
)
def test_a_change_on_the_system_drives_is_refused_while_the_system_array_isnt_whole(sc, decl, what):
    assert errors(gone(sc()), decl()) == [held_refusal(*what)]


def test_a_volume_group_declared_encrypted_is_refused_while_held_when_its_array_carries_another_label():
    sc = gone(mirror_built())
    sc["arrays"]["vms"]["content"]["luks"]["label"] = "other"
    assert errors(sc, mirror_declared()) == [held_refusal("vms encrypted")]


def test_a_stray_partition_on_a_system_drive_is_refused_while_held_naming_what_would_change():
    sc = gone(mirror_built())
    sc["drives"][H1]["partitions"].append(
        {"n": 6, "start": VMS_PART_START + 20 * GIB // 512, "size": 2048, "type": LINUX}
    )
    assert errors(sc, mirror_declared()) == [held_refusal(f"delete_partition {H1}:6")]


def test_a_mirror_held_while_the_system_array_isnt_whole_doesnt_change_the_surviving_half_refusal():
    sc = gone(half_vms({"md": "vms"}))
    sc["arrays"]["vms"] = {}
    assert errors(sc, mirror_declared())[0].startswith(
        "vms: the partitions named vms aren't one mirror on every drive of the array system, and they hold something: "
        f"{H1} partition 5: the md superblock of host:vms."
    )


def blank_h2(degraded_=1):
    """A mirrored host whose H2 is present and blank, the arrays running on H1."""
    sc = mirror_built()
    sc["drives"][H2] = {"dev": DEV_H2, "size": 1024 * GIB, "firstlba": 34}
    for a in sc["arrays"].values():
        a["degraded"] = degraded_
    return sc


def test_a_system_drive_present_and_blank_is_held_while_the_roots_array_runs_on_the_other():
    result = plan(blank_h2(), mirror_declared())
    why = [f"{DEV_H2} ({H2}) is blank, with no partition table"] + GONE_WHY[1:]
    assert (result["errors"], result["actions"], result["notes"]) == ([], [], [held_note(*why)])


def test_a_replacement_partitioned_for_the_system_but_not_yet_for_its_mirror_is_held():
    sc = mirror_built()
    sc["drives"][H2]["partitions"].pop()
    sc["arrays"]["vms"]["degraded"] = 1
    result = plan(sc, mirror_declared())
    assert (result["errors"], result["actions"]) == ([], [])
    assert result["notes"] == [held_note(degraded("host:vms", "/dev/md127", pnode(DEV_H1, 5)))]


def test_a_blank_system_drive_under_a_whole_roots_array_is_refused():
    assert errors(blank_h2(0), no_vms())[0] == (
        f"the root's array /dev/md2 has no member on {H2}, a drive of the array system, and isn't degraded. {REINSTALL}"
    )


def test_a_system_drive_with_a_table_that_isnt_gpt_is_refused_while_the_roots_array_runs_on_the_other():
    sc = blank_h2()
    sc["drives"][H2].update(table="dos", partitions=[{"n": 1, "start": 2048, "size": 2048}])
    assert errors(sc, mirror_declared()) == [f"{DEV_H2} ({H2}) has a dos partition table, not GPT. {REINSTALL}"]


def removed_from_root(sc):
    """H2's root partition removed from the root's array, still carrying its superblock."""
    sc["arrays"]["2"].update(degraded=1, removed=[pnode(DEV_H2, 3)])
    return sc


def test_a_member_removed_from_the_roots_array_that_keeps_its_superblock_holds_the_system_array():
    result = plan(removed_from_root(mirror_built()), mirror_declared())
    assert (result["errors"], result["actions"]) == ([], [])
    assert result["notes"] == [held_note(degraded("rescue:2", "/dev/md2", pnode(DEV_H1, 3)))]


def test_a_removed_member_on_a_drive_off_the_system_array_is_refused():
    sc = mirrored()
    sc["drives"]["ata-X"] = {
        "dev": "/dev/sdc",
        "size": 1024 * GIB,
        "partitions": [{"n": 1, "start": 2048, "size": 83886080, "content": {"md": "2"}}],
    }
    sc["arrays"]["2"].update(degraded=1, removed=["/dev/sdc1"])
    decl = no_vms()
    decl["hardware_drives"].append("ata-X")
    md = sorted([pnode(DEV_H1, 3), pnode(DEV_H2, 3)])
    assert errors(sc, decl) == [
        f"mdadm --detail of /dev/md2 names {', '.join(md)}, and mdadm --examine --scan names {', '.join(md + ['/dev/sdc1'])}"
    ]


def test_an_array_that_isnt_degraded_with_a_member_its_detail_doesnt_name_is_refused():
    sc = mirror_built()
    sc["arrays"]["vms"].update(degraded=0, removed=[pnode(DEV_H2, 5)])
    assert errors(sc, mirror_declared()) == [
        f"mdadm --detail of /dev/md127 names {pnode(DEV_H1, 5)}, and mdadm --examine --scan names "
        f"{pnode(DEV_H1, 5)}, {pnode(DEV_H2, 5)}"
    ]


def test_a_removed_member_that_is_a_whole_system_drive_is_refused():
    sc = mirror_built()
    sc["arrays"]["vms"].update(degraded=1, removed=[pnode(DEV_H2, 5)], superblock_members=[pnode(DEV_H1, 5), DEV_H2])
    assert (
        f"mdadm --detail of /dev/md127 names {pnode(DEV_H1, 5)}, and mdadm --examine --scan names {pnode(DEV_H1, 5)}, "
        f"{DEV_H2}"
    ) in errors(sc, mirror_declared())


# The planner's own guard: no action touches the protected set


def guard(tmp_path, capsys, observation, decl, bad):
    """The guard's refusals of a hand-written plan, as `storage_plan.py --guard` gives them."""
    files = []
    for name, value in (("o", observation), ("d", decl), ("p", {"actions": bad})):
        files.append(str(tmp_path / f"{name}.json"))
        (tmp_path / f"{name}.json").write_text(json.dumps(value))
    assert main(["storage_plan.py", "--guard", *files]) == 0
    return json.loads(capsys.readouterr().out)["errors"]


ROOT_PART = uid(A, 3, "part")


@pytest.mark.parametrize(
    "bad, refusal",
    [
        (
            {
                "action": "delete_partition",
                "target": "x",
                "drive": B,
                "number": 1,
                "partuuid": "A0000000-0000-4000-8000-000000000003",
            },
            "delete_partition x names A0000000-0000-4000-8000-000000000003, which is protected; nothing was planned",
        ),
        (
            {"action": "remove_vg", "target": "system", "vg": "system"},
            "remove_vg system names system, which is protected; nothing was planned",
        ),
        (
            {"action": "remove_vg", "target": "x", "vg_uuid": lvm_uid("system", "vg")},
            f"remove_vg x names {lvm_uid('system', 'vg')}, which is protected; nothing was planned",
        ),
        (
            {"action": "erase_luks", "target": A2, "device": A2},
            f"erase_luks {A2} reaches {A2}, which is protected; nothing was planned",
        ),
        (
            {
                "action": "wipe_drive",
                "target": "x",
                "partition_paths": ["/dev/disk/by-partuuid/a0000000-0000-4000-8000-000000000001"],
            },
            "wipe_drive x reaches /dev/disk/by-partuuid/a0000000-0000-4000-8000-000000000001, which is protected; nothing was planned",
        ),
        (
            {"action": "format_luks", "target": "x", "device": A},
            f"format_luks x reaches {A}, which is protected; nothing was planned",
        ),
        (
            {"action": "close_luks", "target": "x", "mapper": f"luks-{ROOT_LUKS}"},
            f"close_luks x reaches /dev/mapper/luks-{ROOT_LUKS}, which is protected; nothing was planned",
        ),
        (
            {"action": "wipe_drive", "target": "x", "drive": A},
            "wipe_drive x would re-create the system drive's table; nothing was planned",
        ),
        (
            {"action": "create_partition", "target": "x", "drive": A, "number": 4, "new_table": True},
            "create_partition x would re-create the system drive's table; nothing was planned",
        ),
        (
            {"action": "delete_partition", "target": "x", "drive": A, "number": 1},
            "delete_partition x names partition 1 of the system drive, which is protected; nothing was planned",
        ),
        (
            {"action": "erase_luks", "target": "root", "device": f"/dev/disk/by-uuid/{ROOT_LUKS}"},
            f"erase_luks root reaches /dev/disk/by-uuid/{ROOT_LUKS}, which is protected; nothing was planned",
        ),
    ],
    ids=[
        "a protected partition's uuid",
        "the root's volume group by name",
        "the root's volume group by uuid",
        "/boot",
        "the BIOS boot partition by partuuid",
        "the system drive by id",
        "the root's LUKS mapping",
        "wiping the system drive",
        "a new table on the system drive",
        "a protected partition by number",
        "the root's LUKS header by uuid",
    ],
)
def test_the_guard_and_the_invariant_refuse_a_plan_that_touches_the_protected_set(tmp_path, capsys, bad, refusal):
    observation = render(built())
    assert guard(tmp_path, capsys, observation, declared(), [bad]) == [refusal]
    assert breaches(observation, {"actions": [bad]}) != []


@pytest.mark.parametrize(
    "bad, refusal",
    [
        (
            {"action": "stop_array", "target": "x", "uuid": "x", "md_path": "/dev/md1"},
            "stop_array x reaches /dev/md1, which is protected; nothing was planned",
        ),
        (
            {"action": "delete_partition", "target": "x", "drive": H2, "number": 4},
            "delete_partition x names partition 4 of the system drive, which is protected; nothing was planned",
        ),
        (
            {"action": "stop_array", "target": "x", "members": [pnode(DEV_H2, 1)]},
            f"stop_array x reaches {pnode(DEV_H2, 1)}, which is protected; nothing was planned",
        ),
        (
            {"action": "stop_array", "target": "x", "uuid": md_uid("1", "md")},
            f"stop_array x names {md_uid('1', 'md')}, which is protected; nothing was planned",
        ),
    ],
    ids=["/boot's array", "a boot partition on the second drive", "an EFI array member", "/boot's array by md UUID"],
)
def test_the_guard_and_the_invariant_refuse_a_plan_that_touches_a_mirrored_hosts_protected_set(
    tmp_path, capsys, bad, refusal
):
    observation = render(mirrored())
    assert guard(tmp_path, capsys, observation, no_vms(), [bad]) == [refusal]
    assert breaches(observation, {"actions": [bad]}) != []


def test_the_guard_passes_a_plan_that_only_touches_other_drives(tmp_path, capsys):
    bad = {"action": "wipe_drive", "target": B, "drive": B, "device": f"/dev/disk/by-id/{B}"}
    assert guard(tmp_path, capsys, render(built()), declared(), [bad]) == []


# Observing: the follow-up commands


def first_round(observation):
    """The observation's first round: the static keys and the drives' own."""
    keep = (
        "lsblk",
        "findmnt",
        "fstab",
        "crypttab",
        "pvs",
        "pvs-all",
        "vgs",
        "lvs",
        "pvs-segments",
        "mdadm-examine",
        "domains",
    )
    return {
        "commands": {
            k: v
            for k, v in observation["commands"].items()
            if k in keep or k.split(":")[0] in ("resolve", "sfdisk", "md-member")
        }
    }


def run_probes(probes, full):
    return {p["key"]: full["commands"][p["key"]] for p in probes}


def test_the_probes_name_every_follow_up_command_in_two_rounds_and_the_vm_disks_after_them():
    sc = hdd_built(built())
    sc["domains"] = {"web": [{"dev": "/dev/data/disk"}, {"pool": "vms", "volume": "x"}]}
    full = render(sc)
    first = first_round(full)
    second = {"commands": {**first["commands"], **run_probes(storage_probes(first, {}), full)}}
    third = {"commands": {**second["commands"], **run_probes(storage_probes(second, {}), full)}}
    third["commands"].update(run_probes(storage_vm_probes(third, {}), full))
    assert sorted(third["commands"]) == sorted(full["commands"])
    assert not [p for p in storage_probes(first, {}) if p["key"].startswith("luks-dump:")]


def test_each_probe_runs_the_command_its_key_names():
    full = render(hdd_built(built()))
    probes = {p["key"]: p["argv"] for p in storage_probes(full, {})}
    assert probes["mdadm-detail:md127"] == ["mdadm", "--detail", "--export", "/dev/md127"]
    assert probes["md-degraded:md127"] == ["cat", "/sys/block/md127/md/degraded"]
    assert probes[f"crypt-status:luks-{DATA_LUKS}"] == ["cryptsetup", "status", f"luks-{DATA_LUKS}"]
    assert probes["wipefs:nvme0n1p4"] == ["wipefs", "--json", "--output", "TYPE,UUID", A4]
    assert probes["luks-dump:nvme1n1"] == ["cryptsetup", "luksDump", "/dev/nvme1n1"]
    assert "wipefs:system-root" not in probes


@pytest.mark.parametrize(
    "key, result",
    [
        ("lsblk", {"rc": 1, "stdout": ""}),
        ("lsblk", {"rc": 0, "stdout": " "}),
        ("lsblk", {"rc": 0, "stdout": "not json"}),
        ("domains", {"rc": 127, "stdout": ""}),
    ],
    ids=["lsblk fails", "lsblk prints nothing", "lsblk not json", "no libvirt"],
)
def test_the_probes_name_nothing_a_failed_listing_doesnt_show(key, result):
    sc = built()
    sc["domains"] = {"web": []}
    obs = render(sc)
    obs["commands"][key] = result
    probes = [p["key"].split(":")[0] for p in storage_probes(obs, {})]
    assert ("wipefs" in probes, "dumpxml" in probes) == (key != "lsblk", key != "domains")


def test_vm_probes_name_each_block_disks_device_and_skip_volumes_and_unreadable_definitions():
    sc = built()
    sc["domains"] = {"web": [{"pool": "vms", "volume": "x"}, {"dev": "/dev/data/disk"}], "db": [{"dev": DEV_B}]}
    obs = render(sc)
    obs["commands"]["dumpxml:db"]["rc"] = 1
    obs["commands"]["dumpxml:bad"] = {"rc": 0, "stdout": "<domain"}
    assert storage_vm_probes(obs, {}) == [
        {
            "key": "vm-disk:web:vdb",
            "argv": ["lsblk", "--nodeps", "--noheadings", "--paths", "--output", "NAME", "/dev/data/disk"],
        }
    ]


def test_the_drive_commands_resolve_read_the_table_and_the_superblock_of_each_drive():
    assert storage_drive_commands([A]) == [
        {"key": f"resolve:{A}", "argv": ["readlink", "-e", f"/dev/disk/by-id/{A}"]},
        {"key": f"sfdisk:{A}", "argv": ["sfdisk", "--json", f"/dev/disk/by-id/{A}"]},
        {"key": f"md-member:{A}", "argv": ["mdadm", "--examine", "--export", f"/dev/disk/by-id/{A}"]},
    ]


def test_collecting_keeps_each_commands_exit_code_and_output_and_adds_to_an_observation():
    results = [
        {"item": {"key": "lsblk"}, "rc": 0, "stdout": "{}", "stderr": "x"},
        {"item": {"key": "domains"}, "rc": 127},
    ]
    assert storage_collect(results, {"commands": {"vgs": {"rc": 0, "stdout": "v"}}}) == {
        "commands": {
            "vgs": {"rc": 0, "stdout": "v"},
            "lsblk": {"rc": 0, "stdout": "{}"},
            "domains": {"rc": 127, "stdout": ""},
        }
    }
    assert storage_collect([]) == {"commands": {}}


LUKS1_DUMP = (
    "LUKS header information for /dev/nvme1n1\n\nVersion:       \t1\nCipher name:   \taes\nPayload offset:\t4096\n"
    "MK bits:       \t512\nMK digest:     \t3a 1f 00\nMK salt:       \t3a 1f 00\nMK iterations: \t1000\n"
    f"UUID:          \t{DATA_LUKS}\n\nKey Slot 0: ENABLED\n\tIterations:  \t1000\n\tSalt:        \t3a 1f 00\n"
    "\tKey material offset:\t8\nKey Slot 1: DISABLED\n"
)


def test_a_saved_luks1_header_keeps_no_salt_digest_or_key_slot():
    obs = render(built())
    obs["commands"]["luks-dump:nvme1n1"]["stdout"] = LUKS1_DUMP
    kept = storage_dump_safe(obs)["commands"]["luks-dump:nvme1n1"]["stdout"]
    assert f"UUID:          \t{DATA_LUKS}" in kept
    assert not re.search(r"(?i)salt|digest|key slot|key material|iterations", kept)


def test_the_saved_observation_keeps_only_a_luks_headers_uuid_label_and_data_segment_and_still_plans_the_same():
    obs = render(built())
    obs["commands"]["luks-dump:nvme1n1"]["stdout"] += "\tSalt:  3a 1f 00\n"
    safe = storage_dump_safe(obs)
    assert safe["commands"]["luks-dump:nvme1n1"]["stdout"] == (
        f"LUKS header information\nVersion:       \t2\nUUID:          \t{DATA_LUKS}\nLabel:         \tdata\n"
        "Data segments:\n  0: crypt\n\toffset: 16777216 [bytes]\n\tlength: (whole device)\n\tsector: 4096 [bytes]\n"
    )
    assert safe["commands"]["lsblk"] == obs["commands"]["lsblk"]
    assert storage_plan(safe, declared()) == storage_plan(obs, declared())


# What the role's other steps take from the observation


def test_prepare_names_the_luks_volumes_the_run_keeps_and_whether_each_is_open():
    sc = built()
    sc["drives"][B]["content"]["luks"]["open"] = False
    assert storage_prepare(render(sc), declared()) == [
        {"vg": "data", "device": DEV_B, "uuid": DATA_LUKS, "label": "data", "open": False},
        {"vg": "vms", "device": A4, "uuid": VMS_LUKS, "label": "vms", "open": True},
    ]


@pytest.mark.parametrize(
    "data, vms",
    [
        (("data", {"on": B}), ("vms", {"on": A, "size_gib": 100})),
        (("store", {"on": B, "encrypted": True}), VMS_DECL),
        (("data", {"on": C, "encrypted": True}), VMS_DECL),
    ],
    ids=["unencrypted", "renamed", "moved to a drive not observed"],
)
def test_prepare_never_names_a_luks_volume_the_run_will_erase(data, vms):
    expected = ["vms"] if vms[1].get("encrypted") else []
    assert [p["vg"] for p in storage_prepare(render(built()), declared(vms, data))] == expected


@pytest.mark.parametrize(
    "array",
    [{}, {"dev": "/dev/md126", "name": "rescue:hdd"}, {"name": "hdd", "examine_name": False}],
    ids=["as made", "assembled under another name", "listed without a name"],
)
def test_prepare_finds_an_arrays_luks_volume_whatever_it_assembled_as(array):
    sc = hdd_built()
    sc["arrays"]["hdd"].update(array)
    assert storage_prepare(render(sc), hdd_declared()) == [
        {"vg": "hdd", "device": array.get("dev", HDD_MD), "uuid": HDD_LUKS, "label": "hdd", "open": True}
    ]


def test_prepare_finds_a_mirrors_luks_volume_on_the_system_array():
    assert storage_prepare(render(mirror_built()), mirror_declared()) == [
        {"vg": "vms", "device": "/dev/md127", "uuid": VMS_LUKS, "label": "vms", "open": True}
    ]


def test_prepare_names_nothing_for_volume_groups_without_luks():
    assert storage_prepare(render(plain_built()), plain_declared()) == []


def test_prepare_and_reprobe_name_nothing_from_an_observation_missing_a_key():
    obs = render(edit(built(), "lsblk", None))
    assert (storage_prepare(obs, declared()), storage_reprobe(obs, declared())) == ([], [])


def test_reprobe_names_the_drives_partitions_arrays_and_luks_mappings_on_the_host_files_drives_never_a_logical_volume():
    sc = hdd_built(built())
    sc["unlisted"] = {"usb-Z": {"dev": "/dev/sdz", "size": 8 * GIB, "content": {"fs": "ext4"}}}
    assert storage_reprobe(render(sc), hdd_declared()) == sorted(
        [DEV_A, A1, A2, A3, A4, DEV_B, DEV_C, DEV_D, HDD_MD, ROOT_MAPPER, VMS_MAPPER, DATA_MAPPER, HDD_MAPPER]
    )


def esc(s):
    return s.replace("-", "\\x2d")


def test_wiring_lists_the_crypttab_lines_the_units_libvirt_waits_for_and_the_roots_luks_uuid():
    assert storage_wiring(render(built()), declared()) == {
        "errors": [],
        "crypttab": [
            f"luks-{DATA_LUKS} UUID={DATA_LUKS} /etc/luks/data.key luks,nofail,x-systemd.device-timeout=90s",
            f"luks-{VMS_LUKS} UUID={VMS_LUKS} /etc/luks/vms.key luks,nofail,x-systemd.device-timeout=90s",
        ],
        "units": [
            f"systemd-cryptsetup@{esc('luks-' + DATA_LUKS)}.service",
            f"systemd-cryptsetup@{esc('luks-' + VMS_LUKS)}.service",
        ],
        "mdadm": [],
        "luks": [{"vg": "data", "device": DEV_B, "uuid": DATA_LUKS}, {"vg": "vms", "device": A4, "uuid": VMS_LUKS}],
        "arrays": False,
        "root_luks_uuid": ROOT_LUKS,
        "root_luks_device": A3,
        "root_md_uuid": None,
        "omit_mdraid": False,
    }


def test_wiring_gives_an_arrays_mdadm_line_and_device_units_for_unencrypted_volume_groups():
    sc = hdd_plain()
    sc["drives"][A]["partitions"].append(dict(vms_part(), type=T_LVM, content={"pv": {"vg": "vms"}}))
    sc["drives"][B]["content"] = {"pv": {"vg": "data"}}
    decl = hdd_plain_declared()
    decl["storage"]["volume_groups"].update(vms={"on": A, "size_gib": 100}, data={"on": B})
    w = storage_wiring(render(sc), decl)
    u = md_uid("hdd", "md")
    assert (w["errors"], w["crypttab"], w["luks"]) == ([], [], [])
    assert w["mdadm"] == [f"ARRAY /dev/md/hdd metadata=1.2 UUID={u} name=host:hdd"]
    assert w["units"] == [
        f"dev-disk-by\\x2did-{esc(B)}.device",
        f"dev-disk-by\\x2did-md\\x2duuid\\x2d{u}.device",
        f"dev-disk-by\\x2dpartuuid-{esc(uid(A, 4, 'part'))}.device",
    ]
    assert (w["arrays"], w["omit_mdraid"], w["root_md_uuid"]) == (True, True, None)


def test_a_host_with_a_degraded_data_array_is_wired_as_a_whole_one():
    sc = hdd_built()
    sc["arrays"]["hdd"]["degraded"] = 1
    assert storage_wiring(render(sc), hdd_declared()) == storage_wiring(render(hdd_built()), hdd_declared())


@pytest.mark.parametrize("sc", [mirror_built, lambda: gone(mirror_built())], ids=["whole", "degraded"])
def test_wiring_of_a_mirrored_host_keeps_md_in_the_initramfs_and_names_the_roots_array(sc):
    w = storage_wiring(render(sc()), mirror_declared())
    assert w["errors"] == []
    assert w["mdadm"] == [f"ARRAY /dev/md/vms metadata=1.2 UUID={VMS_MD} name=host:vms"]
    assert (w["arrays"], w["omit_mdraid"], w["root_md_uuid"]) == (True, False, md_uid("2", "md"))
    assert (w["root_luks_device"], w["root_luks_uuid"]) == ("/dev/md2", MIRROR_ROOT_LUKS)


def test_wiring_of_an_unencrypted_mirror_waits_for_its_array():
    sc = mirror_built()
    sc["arrays"]["vms"]["content"] = {"pv": {"vg": "vms"}}
    w = storage_wiring(render(sc), mirror_declared(("vms", {"on": "system", "size_gib": 20})))
    assert w["units"] == [f"dev-disk-by\\x2did-md\\x2duuid\\x2d{VMS_MD}.device"]


def test_wiring_of_an_unencrypted_root_names_no_root_luks_volume():
    sc = plain_root()
    sc["drives"][A]["partitions"].append(dict(vms_part(), type=T_LVM, content={"pv": {"vg": "vms"}}))
    decl = with_vgs(declared(), vms={"on": A, "size_gib": 100})
    decl["storage"]["system"]["encrypted"] = False
    w = storage_wiring(render(sc), decl)
    assert (w["errors"], w["root_luks_device"], w["root_luks_uuid"]) == ([], None, None)


@pytest.mark.parametrize(
    "sc, error",
    [
        (
            host,
            "after the run, the plan still has actions: create_partition vms, format_luks data, format_luks vms, "
            "open_luks data, open_luks vms, create_vg data, create_vg vms",
        ),
        (
            lambda: edit(built(), "lsblk", None),
            "the observation has no lsblk (lsblk --json --bytes --paths -o NAME,TYPE,SIZE,PKNAME,START,LOG-SEC,MOUNTPOINTS)",
        ),
    ],
    ids=["actions left", "refused"],
)
def test_wiring_fails_when_the_host_still_differs_from_the_host_file_after_the_run(sc, error):
    w = storage_wiring(render(sc()), declared())
    assert (w["errors"], w["crypttab"], w["units"]) == ([error], [], [])


@pytest.mark.parametrize(
    "path, unit",
    [("/.x/a.b_c:d é/", "\\x2ex-a.b_c:d\\x20\\xe9"), ("/dev/.x", "dev-.x")],
    ids=["a leading dot and non-ascii", "a dot inside"],
)
def test_systemd_escape_escapes_as_systemd_escape_path_does(path, unit):
    assert systemd_escape_path(path) == unit


# Showing the plan


@pytest.mark.parametrize(
    "action, facts, absent",
    [
        ({"action": "wipe_drive", "target": B, "holds": ["ext4", "partition 1"]}, ["ext4", "partition 1"], []),
        ({"action": "wipe_drive", "target": B, "holds": []}, ["nothing"], []),
        (
            {"action": "create_partition", "target": "vms", "number": 4, "drive": A, "start": 2048, "end": 4095},
            ["4", A, "2048", "4095"],
            ["GPT"],
        ),
        (
            {"action": "create_partition", "target": "vms", "number": 4, "drive": A, "start": 2048, "end": 4095}
            | {"new_table": True},
            ["4", A, "2048", "4095", "new GPT"],
            [],
        ),
        ({"action": "resize_partition", "target": "vms", "direction": "grow", "end": 99}, ["grow", "99"], []),
        ({"action": "resize_luks", "target": "vms", "direction": "shrink", "size": 8}, ["shrink", "8 sectors"], []),
        ({"action": "resize_luks", "target": "vms", "direction": "grow", "size": None}, ["grow", "fill"], []),
        ({"action": "resize_pv", "target": "vms", "direction": "shrink", "size": 8}, ["shrink", "8 bytes"], []),
        ({"action": "pvmove", "target": "vms", "source": "5-9", "dest": ["0-1", "3-5"]}, ["5-9", "0-1", "3-5"], []),
        (
            {"action": "format_luks", "target": "vms", "device": "/dev/x", "replaces": ["ext4"]},
            ["/dev/x", "replaces ext4"],
            [],
        ),
        ({"action": "format_luks", "target": "vms", "device": "/dev/x", "replaces": []}, ["/dev/x"], ["replaces"]),
        (
            {"action": "create_vg", "target": "vms", "device": "/dev/x", "base": "/dev/y", "replaces": ["ext4"]},
            ["/dev/x", "replaces ext4"],
            ["/dev/y"],
        ),
        ({"action": "create_vg", "target": "vms", "device": None, "base": "/dev/y"}, ["LUKS", "/dev/y"], []),
        ({"action": "remove_vg", "target": "vms"}, [], []),
    ],
    ids=[
        "a wipe names what it destroys",
        "a wipe of an empty drive says so",
        "a partition's place",
        "a partition on a new table",
        "a grow's end",
        "a shrink's size in sectors",
        "a grow to fill",
        "a shrink's size in bytes",
        "a move's extents",
        "a format names what it replaces",
        "a format on a blank device",
        "a volume group on its device",
        "a volume group on a LUKS volume still to open",
        "an action with nothing more to say",
    ],
)
def test_each_action_is_shown_in_one_line_with_what_the_operator_needs_to_check(action, facts, absent):
    line = storage_describe(action)
    assert line.startswith(f"{action['action']} {action['target']}") and "\n" not in line
    assert [f for f in facts if f not in line] == []
    assert [a for a in absent if a in line] == []


def test_the_erasing_actions_are_listed_apart_and_the_rest_left_out():
    actions = [
        {"action": "wipe_drive", "target": "sdb", "holds": ["vms"]},
        {"action": "remove_vg", "target": "old"},
        {"action": "erase_luks", "target": "md1"},
        {"action": "delete_partition", "target": "sda3"},
        {"action": "retire_pool", "target": "old"},
        {"action": "stop_array", "target": "md5"},
        {"action": "format_luks", "target": "md2", "device": "/dev/md2", "replaces": ["an ext4 file system"]},
        {"action": "format_luks", "target": "md3", "device": "/dev/md3"},
        {"action": "create_partition", "target": "sdc1", "number": 1, "drive": "sdc", "start": 2048, "end": 4096},
        {"action": "close_luks", "target": "md4"},
    ]
    erases = storage_erases(actions)
    assert [line.split()[1] for line in erases] == ["sdb", "old", "md1", "sda3", "old", "md5", "md2"]
    assert "holds vms" in erases[0] and "replaces an ext4 file system" in erases[6]


# The ops' preflight before destroying a device


def rows(*devs):
    return json.dumps({"blockdevices": [dict({"maj:min": "8:16", "mountpoints": [None]}, **d) for d in devs]})


ME = json.dumps({"blockdevices": [{"name": "/dev/sdb", "maj:min": "8:16"}]})


@pytest.mark.parametrize(
    "tree, protected, below, mounts, problems",
    [
        (rows({"name": "/dev/sdb", "type": "disk"}), [], [], True, []),
        (rows({"name": "/dev/sdb", "type": "disk"}), ["/dev/sdb"], [], True, ["/dev/sdb is protected"]),
        (
            rows({"name": "/dev/sdb", "type": "disk", "mountpoints": ["/srv", None]}),
            [],
            [],
            True,
            ["/dev/sdb is mounted at /srv"],
        ),
        (rows({"name": "/dev/sdb", "type": "disk", "mountpoints": ["/srv"]}), [], [], False, []),
        (
            rows(
                {"name": "/dev/sdb", "type": "disk"},
                {"name": "/dev/sdb1", "type": "part"},
                {"name": "/dev/dm-3", "type": "crypt"},
            ),
            [],
            ["part"],
            True,
            ["/dev/dm-3 (crypt) is open on it"],
        ),
    ],
    ids=["nothing on it", "protected", "mounted", "mounts not checked", "held"],
)
def test_the_preflight_passes_a_device_with_nothing_on_it_and_refuses_one_protected_mounted_or_held(
    tree, protected, below, mounts, problems
):
    assert storage_preflight(tree, ME, protected, below, mounts) == problems


@pytest.mark.parametrize(
    "tree, ident",
    [
        (json.dumps({"blockdevices": [{"name": "/dev/sda", "maj:min": "8:0"}]}), ME),
        (json.dumps({"blockdevices": []}), ME),
        (rows({"name": "/dev/sdb", "type": "disk"}), json.dumps({"blockdevices": [{"name": "/dev/sdb"}]})),
        (rows({"name": "/dev/sdb", "type": "disk"}), json.dumps({"blockdevices": []})),
    ],
    ids=["another device first", "an empty tree", "no number of its own", "no row of its own"],
)
def test_the_preflight_refuses_a_tree_that_doesnt_start_with_the_device_itself(tree, ident):
    first = (json.loads(tree)["blockdevices"] or [{}])[0]
    me = (json.loads(ident)["blockdevices"] or [{}])[0]
    assert storage_preflight(tree, ident, []) == [
        f"lsblk lists {first.get('name')} ({first.get('maj:min')}) first, not {me.get('name')} ({me.get('maj:min')})"
    ]


def test_the_preflight_knows_a_luks_mapping_by_lsblks_own_name_and_number_for_it():
    tree = json.dumps(
        {"blockdevices": [{"name": "/dev/mapper/luks-x", "maj:min": "253:3", "type": "crypt", "mountpoints": [None]}]}
    )
    ident = json.dumps({"blockdevices": [{"name": "/dev/dm-3", "maj:min": "253:3"}]})
    assert storage_preflight(tree, ident, []) == []

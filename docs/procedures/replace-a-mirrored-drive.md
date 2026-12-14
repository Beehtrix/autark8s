# Replacing a drive of a mirrored host

Gives a host whose system is on a mirror a new drive in place of a failed one, without a reinstall. A host is mirrored when `storage.system.on` in its host file names an array.

- **Needs:** the host running on its good drive and reachable over SSH, its host file in `topology/hosts/`, and either of these:
  - the drive failed and is still in the host;
  - the drive failed and the provider has already replaced it with a blank one.
- **Leaves:** every array whole on both drives, the boot loader on both, and the host file naming the new drive. `autark8s-prove-mirror <host>` prints `PASS`.
- **Covers a BIOS host.** On a UEFI host the steps refill every array, the EFI partition's included, but none gives the new drive a boot entry in the firmware, and `autark8s-prove-mirror` refuses a UEFI host. `Missing: no steps are recorded for a UEFI host's boot entry.`

Run the commands marked `ssh` on the host, as root, in one shell kept open from step 1 to step 9: `ssh root@<ip>`. The shell holds names (`GOOD`, `BAD`, `GK`, `BK`, `NEW`) that the steps use. If you lose the shell, for instance in a reboot, open a new one and run the naming lines of step 2 and step 4 again: a step that finds a name empty stops and says so. After step 6, the steps left need only `NEW=` from step 4. If you run step 4's whole block then, its last line prints `STOP: … holds a member of an array`: that is expected, since the new drive now holds the members step 6 added. `<ip>` is the `address` in the host file. Run the rest from the repo root. Steps 2 to 8 change the host or ask the provider, so a person runs them, or says OK to each. Steps 1, 9 and 10 only read.

**The host runs on one drive until step 9 ends.** If that drive fails too, the data is lost. A rebuild takes as long as the arrays are big. On HDDs, `/boot`, the root and a 20 GiB volume group together take a few minutes, and a volume group that takes the rest of two 6 TB drives takes 9 to 14 hours: it syncs at 112 MB/s at its start and 175 MB/s at 28%. The pools stay usable meanwhile, and a reboot only pauses the rebuild. Until step 8 is done, though, a reboot may not come back: step 5 copies GRUB's boot code to the new drive and empties its BIOS boot partition, which stays empty until step 8, so if the firmware tries the new drive first it finds no core image. Whether it then falls through to the good drive is untested. Avoid a reboot until step 8; if one happens and the host doesn't come back, boot a rescue system, and step 8 run from there is the way back. A provider without one has no way back here but a reinstall ([the way back](../troubleshooting/host-boot-and-unlock.md#the-way-back)).

While a big array rebuilds, an `autark8s host configure` run is slow, not hung. Its storage plan takes several minutes where it takes 37 seconds otherwise, because `mdadm --examine` of each whole drive waits on the HDDs' heads. What the playbook does, step by step: [host](../reference/playbooks/host.md).

When a step fails or refuses, [host-storage.md](../troubleshooting/host-storage.md) and [host-boot-and-unlock.md](../troubleshooting/host-boot-and-unlock.md) say what to look at.

## 1. Find the failed drive

```
cat /proc/mdstat
ls -l /dev/disk/by-id/<id 1> /dev/disk/by-id/<id 2>
```

`<id 1>` and `<id 2>` are the `drives` of the system array in the host file (`storage.arrays.<array>`).

- **A drive that is gone or dead:** every array shows one member missing, `[2/1]` with `[U_]` or `[_U]`.
- **A drive that is failing:** only the arrays that hit errors show `[U_]` or `[_U]`, and the others still show `[UU]`. The failed drive is the one with a member marked `(F)`, such as `sdb3[1](F)`, or missing, in any array. Don't take a drive for the good one because some arrays are `[UU]`.
- The kernel's names, `sda` and `sdb`, can swap after any reboot. Map them to ids here, every time, and use only the ids after this step.
- Which id is that drive: `ls -l` prints each id as a link, `<id> -> ../../sdb`. The drive with the `(F)` or missing members is the id whose arrow ends in the same name, `sdb` for `sdb3[1](F)`. For a drive that is gone, it is the id `ls` doesn't find.
- Write down the failed drive's id and the other one's, the good drive's. The failed drive's serial is the last part of its id: `S0000001` in `ata-EXAMPLE_HDD_6TB_S0000001`.

## 2. Take the failed drive's members out of every array

Name the drives. `<good id>` and `<bad id>` are the ids from step 1:

```
GOOD=/dev/disk/by-id/<good id>
BAD=/dev/disk/by-id/<bad id>
GK=$(basename "$(readlink -f "$GOOD")")
BK=$(basename "$(readlink -f "$BAD")")
ok=yes
[ -n "$GK" ] && [ -n "$BK" ] && [ "$GK" != "$BK" ] || { echo "STOP: the two ids name the same drive, or one is empty"; ok=no; }
for b in /sys/block/md*; do
  compgen -G "$b/slaves/$GK*" >/dev/null || compgen -G "$b/slaves/$BK*" >/dev/null || continue
  grep -qs in_sync "$b"/md/dev-"$GK"*/state || { echo "STOP: ${b##*/} has no in_sync member on $GOOD"; ok=no; }
done
[ "$ok" = yes ] && echo ok
```

- It prints `ok`: `$GOOD` and `$BAD` are different drives, and every array that has a member on either of them has an in-sync member on `$GOOD`. So nothing below takes away an array's last good copy.
- If it prints a `STOP:` line, or nothing, stop: `$GOOD` is not the good drive, or an id is wrong. Go back to step 1.

If the drive is still in the host, fail and remove each of its members. A drive that holds no member of any array, such as a wiped drive after a reboot, has none to remove: go on to step 4.

```
[ "$ok" = yes ] && for p in /sys/block/md*/slaves/"$BK"*; do
  [ -e "$p" ] || continue
  md=$(basename "$(dirname "$(dirname "$p")")"); part=${p##*/}
  mdadm /dev/"$md" --fail /dev/"$part" --remove /dev/"$part"
done
```

- Each array prints only `mdadm: hot removed /dev/<part> from /dev/<array>`.

If Hetzner has already replaced it, its members are gone, and the arrays only have to forget them:

```
[ "$ok" = yes ] && for b in /sys/block/md*; do mdadm /dev/"${b##*/}" --remove detached; done
```

- Nothing is printed for an array that has no member to forget.

Then `cat /proc/mdstat` shows every array with one member, `[2/1]`, and none `(F)`.

## 3. The provider replaces the drive

Skip this step if the provider has already done it. Ask the provider to replace the drive, naming the host and the drive's serial from step 1; at Hetzner, ask support in Robot and name the host by `provider_id` in the host file. Ask for the same model or a drive at least as big. The host is powered down for it.

- When the host is back, unlock it: `autark8s host unlock <host>`. It reaches the unlock as fast as usual, since the members removed in step 2 are not waited for. The initramfs waits only for a member the arrays still expect, such as a drive that died between a shutdown and the boot, and then starts the root's array without it (dracut's `rd.retry`; that wait is not measured).
- Open a new shell, and run the naming lines and the check of step 2 again, with the same ids: the check must print `ok`, since `$BAD` is gone and `$GOOD` must still be the drive with the members. Then check that `cat /proc/mdstat` shows every array with one member.
- The removal commands of step 2 are not needed again.

## 4. Find the new drive

```
ls -l /dev/disk/by-id/ | grep -v -- -part
```

- The new drive is the id with the new serial in it, linked to a name that is not the good drive's (`$GK`). Its size is the good drive's or more: `lsblk -d -o NAME,SIZE,MODEL,SERIAL`.
- When the new drive is the failed drive, wiped, it has the failed drive's id.

Name it, and define the two checks the next steps use. `<new id>` is that id:

```
NEW=/dev/disk/by-id/<new id>
new_safe() {
  [ -n "$GOOD" ] && [ -n "$GK" ] && [ -n "$NEW" ] || { echo "STOP: a name is empty: run the naming lines of step 2 and step 4"; return 1; }
  NK=$(basename "$(readlink -f "$NEW")")
  { [ -b "/dev/$NK" ] && [ -e "/sys/block/$NK" ] && [ "$NK" != "$GK" ] && ! compgen -G "/sys/block/md*/slaves/$NK*" >/dev/null; } ||
    { echo "STOP: $NEW is missing, isn't a whole drive, is the good drive, or holds a member of an array"; return 1; }
}
new_ok() {
  new_safe || return 1
  [ "$(lsblk -n "/dev/$NK" | wc -l)" = 1 ] &&
    [ "$(blockdev --getsize64 "/dev/$NK")" -ge "$(blockdev --getsize64 "/dev/$GK")" ] ||
    { echo "STOP: $NEW holds partitions, or is smaller than the good drive"; return 1; }
}
new_ok && echo ok
```

- It prints `ok`: `$NEW` is a whole drive other than the good one, holds no member of an array and no partition, and is as big as the good drive.
- A `STOP:` line says which part failed. Never go on with `$NEW` set to the good drive: the next step overwrites `$NEW`.
- If `$NEW` holds partitions from before, such as a drive Hetzner has used, and the only `STOP:` is "holds partitions", `new_safe && wipefs -a "$NEW"` removes its partition table, and `new_ok && echo ok` should then print `ok`. `new_safe` refuses when `$NEW` is missing, is the good drive, or holds a member of a running array, and then `wipefs` doesn't run. It also refuses a partition: `/sys/block/` lists only whole drives, and the good drive's BIOS boot partition is a member of no array.
- If a used drive's old superblocks were assembled by the kernel into an array of their own, `new_safe` stops with "holds a member of an array". `cat /proc/mdstat` shows it: an array with no member on the good drive (`$GK`), only on the new one. Stop that array, `mdadm --stop /dev/<that array>`, then wipe as above. Never stop an array that has a member on the good drive: that is the host's own.
- Run again after step 5, the check stops with "holds partitions": those are the partitions step 5 copied. It isn't a reason to wipe.

## 5. Copy the partition table from the good drive

The checks run here again, in front of the command. In a new shell `new_ok` doesn't exist, and the command doesn't run.

```
new_ok && sgdisk --replicate="$NEW" "$GOOD" && sgdisk --randomize-guids "$NEW"
```

- **`--replicate=` names the target:** the drive that is overwritten, `$NEW`. **The last argument is the source:** the drive that is read, `$GOOD`. Swapped, the command destroys the good drive's partition table, and the host's only copy of its data with it.
- `--randomize-guids` gives the new drive its own disk and partition GUIDs: two drives with the same GUIDs confuse the kernel and GRUB.
- Both print `The operation has completed successfully.`
- If `$NEW` is bigger than `$GOOD`, also run `sgdisk --move-second-header "$NEW"`, so the backup table sits at its end.

Check that the new drive has the same partitions at the same sizes and a different disk GUID:

```
udevadm settle
sgdisk -p "$GOOD"; sgdisk -p "$NEW"
```

- Both list the same partition numbers, start sectors and names: 1 the BIOS boot partition (on a UEFI host, the EFI partition), 2 `/boot`, 3 the root, then one per volume group on the system array. Only `Disk identifier (GUID)` differs.

Empty the new drive's BIOS boot partition. On a used drive it may hold an old core image:

```
new_safe && BB=$(lsblk -rno NAME,PARTTYPE "/dev/$NK" | awk 'tolower($2) == "21686148-6449-6e6f-744e-656564454649" { print $1; exit }') &&
  [ -n "$BB" ] && [ -b "/dev/$BB" ] &&
  dd if=/dev/zero of="/dev/$BB" bs=512 count="$(blockdev --getsz "/dev/$BB")" status=none && echo "emptied /dev/$BB"
```

- It prints `emptied /dev/<name>`, where `<name>` is partition 1 of the new drive, such as `sdb1` or `nvme1n1p1`. `new_safe` sets the drive it looks on, so it is never a partition of the good drive (`$GK`).
- It prints nothing when the new drive has no BIOS boot partition. On a UEFI host that is expected; on a BIOS host, look at the partition list above again.
- This step is untested.

## 6. Add each member back

```
new_safe && for p in /sys/block/md*/slaves/"$GK"*; do
  [ -e "$p" ] || continue
  md=$(basename "$(dirname "$(dirname "$p")")"); n=$(cat /sys/class/block/"${p##*/}"/partition)
  mdadm /dev/"$md" --add "$NEW-part$n"
done
```

- `new_safe` is true until the first member is added, so run the loop once. If one `mdadm` fails, run that array's `mdadm /dev/<array> --add "$NEW-part<n>"` by hand.
- The partition number comes from the good drive's partition, so it is right for `sdb3` and for `nvme0n1p3`. It adds the partition with that number on the new drive to each array: `mdadm: added /dev/disk/by-id/<new id>-part<n>`, once for each array.
- `cat /proc/mdstat` shows one array with `recovery = <n>%` and a finish time. The others wait with `resync=DELAYED` and start one after another.
- If `mdadm` says a partition belongs to another array, it holds an old superblock: `mdadm --zero-superblock "$NEW-part<n>"`, then add it again.

## 7. Record the new drive

From the repo root:

```sh
autark8s host pull <host>
```

- It reads the host over SSH and writes the `hardware` block of the host file again. It prints the failed drive's `hardware.drives` entry taken out (`-`) and the new drive's put in (`+`), with its `id`, size and model. At Hetzner, `autark8s-robot host probe <host> --write --force` does the same, and refreshes `provider_id` and `region` too.

Then in the host file, change the `drives` of `storage.arrays.<array>` from the failed drive's id to the new drive's id, in the same place in the list.

```sh
autark8s host pull <host>
```

- It prints that the hardware block matches the server. Commit the host file in a pull request.

## 8. Put the boot loader on the new drive

Run it as soon as the arrays under `/boot`, the root and, on a UEFI host, `/boot/efi` are whole again, a few minutes after step 6. Don't wait for the volume groups' arrays: they may still be rebuilding, for hours. The arrays are found by their mounts, not by their `md<n>` names:

```
for t in /boot/efi /boot /; do
  src=$(findmnt -no SOURCE "$t") || continue
  for md in $(lsblk -rnso NAME,TYPE "$src" | awk '$2 == "raid1" { print $1 }'); do
    echo "$t $md $(grep -A1 "^$md " /proc/mdstat | grep -o '\[[U_]*\]')"
  done
done
```

- It prints a line for `/boot` and one for `/`, and on a UEFI host one for `/boot/efi`, each ending in `[UU]`, such as `/boot md126 [UU]`. A line ending in `[U_]` or `[_U]` is still rebuilding: run it again in a minute.

Then, on a BIOS host:

```
[ -b "$(readlink -f "${NEW:?name NEW again: step 4}")" ] && grub2-install --target=i386-pc "$(readlink -f "$NEW")"
```

- In a new shell, set only `NEW=` as in step 4. Step 4's check isn't needed here, and stops with "holds a member of an array" now: that is expected.
- It prints `Installing for i386-pc platform.` and `Installation finished. No error reported.`
- It may also print, twice, ``grub2-install: warning: Couldn't find physical volume `(null)'. Some modules may be missing from core image..`` It does when run while the arrays are rebuilding, and not when run after every array is whole. Whether it appears with only the volume groups' arrays rebuilding is not known. The core image it writes is the same as the good drive's either way, and step 10 checks that.
- It writes the boot code into the first 440 bytes of the new drive and GRUB's core image into its BIOS boot partition (partition 1), which step 5 copied.

On a UEFI host the EFI partition is one of the arrays and step 6 refills it. The firmware's boot entries name each drive's EFI partition by its id, and the new drive's partition has a new one, so by the install's scripts the new drive has no entry and the failed drive's entry points at nothing. That isn't proven on a host: `efibootmgr -v` shows the entries, and this procedure has no step for them.

## 9. Wait for the rebuild

```
watch -n 60 cat /proc/mdstat
```

- Each array in turn shows `recovery = <n>%`, then `[UU]`. At the end every array is `[UU]`, and the alert `ArrayDegraded` stops firing.

## 10. Prove it

```
autark8s-prove-mirror <host>
```

- It prints `PASS`: every array whole, the root, `/boot` and the volume groups on them, the boot loader on both drives with the same core image, and `mdadm.conf` naming every array.
- Before step 9 ends it prints `FAIL: array <name> is busy with recover: wait for it to end`.
- `FAIL: the BIOS boot partition of <new id> holds no GRUB core image` means step 8 didn't run. Step 5's `sgdisk --replicate` copied the good drive's 440 bytes of boot code with the partition table, so the drive's first bytes name GRUB; only `grub2-install` writes the core image. Run step 8.
- `FAIL: the core image of <id> differs from the one on <other id>` means the two drives' core images were not written by the same GRUB on this system. It doesn't say which drive is wrong.
  - Run step 8: a used drive keeps its old core image when the emptying in step 5 and step 8 were both skipped.
  - If it still fails, the `grub2` packages were updated since the good drive's core image was written. Run step 8's command for the good drive too, with `$GOOD` in place of `$NEW`. This case is untested.
- Any other line names what is wrong. `FAIL: no boot loader ...`, or a boot code that looks for its core image at another sector than its BIOS boot partition's start, means step 8 didn't write the boot loader to `$NEW`: run it again.

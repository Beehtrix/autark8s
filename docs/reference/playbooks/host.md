# The host playbook

Sets up a host from its topology: base, its resolvers, SSH, storage, libvirt, bridges and VLANs,
the firewall, the API proxy, diagnosis, the libvirt and SMART exporters, and Alloy.
A dry run (`--check`) shows the storage plan first, complete on a host that lacks packages the other roles use.

This page is generated from `playbooks/host.yml` in the host collection and the task files it runs: their header comments, task names and modules.

## Reading the diagrams

Each diagram runs top to bottom, in the order the tasks run. A check ends the host's run where it stands when it fires; otherwise the run goes on down. An arrow's label is when the next step runs, and a dotted arrow is taken only when a task fails. A box is a block or an included task file.

```mermaid
flowchart TB
  k1["A step"]:::step
  k2[["Runs on your machine"]]:::operator
  k3[/"Only shows something"/]:::inform
  k4>"Halts here unless the run is told yes (autark8s_yes)"]:::halt
  k5{{"Refuses here: the host's run stops with an error"}}:::refuse
  k6(["Stops here: the host's run, or the role, ends without an error"]):::stop
  k1 ~~~ k4
  k2 ~~~ k5
  k3 ~~~ k6
```

## The roles in order

```mermaid
flowchart TB
  r1["autark8s_repo"]:::step
  r2["storage"]:::step
  r3["autark8s_repo"]:::step
  r4["base"]:::step
  r5["resolvers"]:::step
  r6["ssh"]:::step
  r7["storage"]:::step
  r8["libvirt"]:::step
  r9["network"]:::step
  r10["nftables"]:::step
  r11["api_proxy"]:::step
  r12["diagnostics"]:::step
  r13["libvirt_exporter"]:::step
  r14["smartctl_exporter"]:::step
  r15["selinux"]:::step
  r16["alloy"]:::step
  r1 --> r2 --> r3 --> r4 --> r5 --> r6 --> r7 --> r8 --> r9 --> r10 --> r11 --> r12 --> r13 --> r14 --> r15 --> r16
```

## autark8s_repo

From `roles/autark8s_repo/tasks/main.yml`.

The install's kickstart writes the same key and repository file, and installs the same package.

```mermaid
flowchart TB
  subgraph p1 ["Find what a dry run can show"]
    subgraph p2 ["Find what a run would install"]
      n3["Look for autark8s-host, which requires every package a host needs"]:::step
      n4["Read what autark8s-host requires"]:::step
      n5["Look for each package it requires"]:::step
      n6[/"Say that a run would install only autark8s-host"/]:::inform
      n7[/"Say which packages a run would install"/]:::inform
      n8(["End the dry run of a host without a package its roles use"]):::stop
    end
  end
  n9["Install the autark8s package signing key"]:::step
  n10["Add the autark8s package repository"]:::step
  n11["Enable EPEL, which has some of a host's packages"]:::step
  n12["Install every package a host needs"]:::step
  n3 --> n4
  n4 --> n5
  n5 --> n6
  n6 --> n7
  n7 --> n8
  n8 --> n9
  n9 --> n10
  n10 --> n11
  n11 --> n12
```

## storage

From `roles/storage/tasks/main.yml`.

Makes the host's drives match its `storage` block: observe, plan, refuse or show, apply, wire the boot.

```mermaid
flowchart TB
  n1{{"Refuse encrypted volume groups without the host's passphrase"}}:::refuse
  n2["Describe the host's declared storage for the planner"]:::step
  n3["Start libvirt's QEMU socket, which the observation asks for the host's VMs"]:::step
  subgraph p4 ["Assemble arrays and open LUKS volumes the host file names"]
    n5["Assemble the arrays found on the drives"]:::step
    subgraph p6 ["Observe the drives before opening anything"]
      n7["Wait for udev to finish probing devices"]:::step
      n8["Run the observation commands"]:::step
      n9["Collect the first observation"]:::step
      n10["Run the follow-up commands"]:::step
      n11["Collect the follow-ups"]:::step
      n12["Run the follow-up commands that the first ones call for"]:::step
      n13["Collect the whole observation"]:::step
      n14["Name each VM block disk's device as lsblk does"]:::step
      n15["Add the VM disks to the observation"]:::step
    end
    n16["Find the LUKS volumes the run keeps"]:::step
    n17["Look for each LUKS volume's keyfile"]:::step
    n18{{"Refuse to open a LUKS volume without its keyfile or the passphrase"}}:::refuse
    n19["Open each closed LUKS volume with its keyfile"]:::step
    n20["Open each closed LUKS volume without a keyfile with the passphrase"]:::step
    n21["Create the keyfiles' folder"]:::step
    n22["Create the keyfile of each LUKS volume the run keeps"]:::step
    n23["Keep each keyfile root's alone"]:::step
    n24["Add each kept volume's keyfile with the passphrase, as after a reinstall"]:::step
    n25["Activate the volume groups"]:::step
  end
  n26["Observe the drives"]:::step
  n27["Plan the changes"]:::step
  n28[["Save the observation for test fixtures"]]:::operator
  n29[/"Show the plan"/]:::inform
  n30{{"Refuse before any change"}}:::refuse
  n31["Apply each action in order"]:::step
  n32["Observe the drives again"]:::step
  n33["Have udev probe again what sits on the host file's drives"]:::step
  subgraph p34 ["Wire the volumes into the boot"]
    n35["Read what the boot wiring needs"]:::step
    n36{{"Fail when the drives still differ from the host file"}}:::refuse
    n37["Create the keyfiles' folder"]:::step
    n38["Keep each keyfile root's alone"]:::step
    n39["Make the host's passphrase a key of each encrypted volume group"]:::step
    n40["Open each encrypted volume group at boot with its keyfile, after root"]:::step
    n41["Assemble each array the role makes under its name at boot"]:::step
    n42["Read /etc/mdadm.conf on a host whose root is on an array"]:::step
    n43{{"Refuse an mdadm.conf that doesn't name the root's array"}}:::refuse
    n44["Leave md out of the initramfs, so the arrays assemble after root and open by keyfile"]:::step
    n45["Remove the initramfs setting where md stays in it"]:::step
    n46["Put the SSH unlock of an encrypted root in the initramfs"]:::step
    n47["Keep the initramfs's network profile off the booted system"]:::step
    n48["Read what the initramfs holds"]:::step
    n49["Rebuild the initramfs when what it holds of md or of the SSH unlock is not what is wanted"]:::step
    n50["Report array events to the journal while there are arrays"]:::step
    n51["Read the root's LUKS UUID from its device"]:::step
    n52{{"Refuse a root LUKS UUID that blkid doesn't confirm"}}:::refuse
    n53["Read the kernels' arguments"]:::step
    n54["Make the initramfs open only the root's LUKS volume"]:::step
    n55["Make the initramfs assemble only the root's array"]:::step
    n56["Create libvirt's drop-in folders"]:::step
    n57["Start libvirt only after the volume groups' devices are there"]:::step
    n58["Remove libvirt's start order without volume groups"]:::step
    n59["List the files in /etc/luks"]:::step
    n60[/"Report files in /etc/luks that no volume group uses"/]:::inform
  end
  n1 --> n2
  n2 -->|"not a dry run"| n3
  n3 -->|"not a dry run"| n5
  n5 --> n7
  n7 --> n8
  n8 --> n9
  n9 --> n10
  n10 --> n11
  n11 --> n12
  n12 --> n13
  n13 --> n14
  n14 --> n15
  n15 --> n16
  n16 --> n17
  n17 --> n18
  n18 --> n19
  n19 --> n20
  n20 --> n21
  n21 --> n22
  n22 --> n23
  n23 --> n24
  n24 --> n25
  n25 --> n26
  n26 --> n27
  n27 --> n28
  n28 --> n29
  n29 --> n30
  n30 -->|"not a dry run"| n31
  n31 -->|"not a dry run"| n32
  n32 --> n33
  n33 -->|"not a dry run"| n35
  n35 --> n36
  n36 --> n37
  n37 --> n38
  n38 --> n39
  n39 --> n40
  n40 --> n41
  n41 --> n42
  n42 --> n43
  n43 --> n44
  n44 --> n45
  n45 --> n46
  n46 --> n47
  n47 --> n48
  n48 --> n49
  n49 --> n50
  n50 --> n51
  n51 --> n52
  n52 --> n53
  n53 --> n54
  n54 --> n55
  n55 --> n56
  n56 --> n57
  n57 --> n58
  n58 --> n59
  n59 --> n60
```

## autark8s_repo

From `roles/autark8s_repo/tasks/main.yml`.

The install's kickstart writes the same key and repository file, and installs the same package.

```mermaid
flowchart TB
  subgraph p1 ["Find what a dry run can show"]
    subgraph p2 ["Find what a run would install"]
      n3["Look for autark8s-host, which requires every package a host needs"]:::step
      n4["Read what autark8s-host requires"]:::step
      n5["Look for each package it requires"]:::step
      n6[/"Say that a run would install only autark8s-host"/]:::inform
      n7[/"Say which packages a run would install"/]:::inform
      n8(["End the dry run of a host without a package its roles use"]):::stop
    end
  end
  n9["Install the autark8s package signing key"]:::step
  n10["Add the autark8s package repository"]:::step
  n11["Enable EPEL, which has some of a host's packages"]:::step
  n12["Install every package a host needs"]:::step
  n3 --> n4
  n4 --> n5
  n5 --> n6
  n6 --> n7
  n7 --> n8
  n8 --> n9
  n9 --> n10
  n10 --> n11
  n11 --> n12
```

## base

From `roles/base/tasks/main.yml`.

```mermaid
flowchart TB
  n1["Remove firewalld, which nftables replaces"]:::step
  n2["Keep time with chrony"]:::step
  n3["Read the kernels' arguments"]:::step
  n4["Turn on pressure stall information, which the kernel ships off"]:::step
  n5[/"Say the running kernel lacks pressure stall information until a reboot"/]:::inform
  n1 --> n2
  n2 --> n3
  n3 --> n4
  n4 --> n5
```

## resolvers

From `roles/resolvers/tasks/main.yml`.

```mermaid
flowchart TB
  n1{{"Refuse a host without its resolvers"}}:::refuse
  n2["Have NetworkManager use the resolvers for every name, whatever a connection's profile lists"]:::step
  n1 --> n2
```

## ssh

From `roles/ssh/tasks/main.yml`.

```mermaid
flowchart TB
  n1["Allow root by key only, and no passwords"]:::step
  n2{{"Check an admin has an SSH key, as removing every key locks everyone out"}}:::refuse
  n3["Authorise exactly the admins' keys for root"]:::step
  n1 --> n2
  n2 --> n3
```

## storage

From `roles/storage/tasks/main.yml`.

Makes the host's drives match its `storage` block: observe, plan, refuse or show, apply, wire the boot.

```mermaid
flowchart TB
  n1{{"Refuse encrypted volume groups without the host's passphrase"}}:::refuse
  n2["Describe the host's declared storage for the planner"]:::step
  n3["Start libvirt's QEMU socket, which the observation asks for the host's VMs"]:::step
  subgraph p4 ["Assemble arrays and open LUKS volumes the host file names"]
    n5["Assemble the arrays found on the drives"]:::step
    subgraph p6 ["Observe the drives before opening anything"]
      n7["Wait for udev to finish probing devices"]:::step
      n8["Run the observation commands"]:::step
      n9["Collect the first observation"]:::step
      n10["Run the follow-up commands"]:::step
      n11["Collect the follow-ups"]:::step
      n12["Run the follow-up commands that the first ones call for"]:::step
      n13["Collect the whole observation"]:::step
      n14["Name each VM block disk's device as lsblk does"]:::step
      n15["Add the VM disks to the observation"]:::step
    end
    n16["Find the LUKS volumes the run keeps"]:::step
    n17["Look for each LUKS volume's keyfile"]:::step
    n18{{"Refuse to open a LUKS volume without its keyfile or the passphrase"}}:::refuse
    n19["Open each closed LUKS volume with its keyfile"]:::step
    n20["Open each closed LUKS volume without a keyfile with the passphrase"]:::step
    n21["Create the keyfiles' folder"]:::step
    n22["Create the keyfile of each LUKS volume the run keeps"]:::step
    n23["Keep each keyfile root's alone"]:::step
    n24["Add each kept volume's keyfile with the passphrase, as after a reinstall"]:::step
    n25["Activate the volume groups"]:::step
  end
  n26["Observe the drives"]:::step
  n27["Plan the changes"]:::step
  n28[["Save the observation for test fixtures"]]:::operator
  n29[/"Show the plan"/]:::inform
  n30{{"Refuse before any change"}}:::refuse
  n31["Apply each action in order"]:::step
  n32["Observe the drives again"]:::step
  n33["Have udev probe again what sits on the host file's drives"]:::step
  subgraph p34 ["Wire the volumes into the boot"]
    n35["Read what the boot wiring needs"]:::step
    n36{{"Fail when the drives still differ from the host file"}}:::refuse
    n37["Create the keyfiles' folder"]:::step
    n38["Keep each keyfile root's alone"]:::step
    n39["Make the host's passphrase a key of each encrypted volume group"]:::step
    n40["Open each encrypted volume group at boot with its keyfile, after root"]:::step
    n41["Assemble each array the role makes under its name at boot"]:::step
    n42["Read /etc/mdadm.conf on a host whose root is on an array"]:::step
    n43{{"Refuse an mdadm.conf that doesn't name the root's array"}}:::refuse
    n44["Leave md out of the initramfs, so the arrays assemble after root and open by keyfile"]:::step
    n45["Remove the initramfs setting where md stays in it"]:::step
    n46["Put the SSH unlock of an encrypted root in the initramfs"]:::step
    n47["Keep the initramfs's network profile off the booted system"]:::step
    n48["Read what the initramfs holds"]:::step
    n49["Rebuild the initramfs when what it holds of md or of the SSH unlock is not what is wanted"]:::step
    n50["Report array events to the journal while there are arrays"]:::step
    n51["Read the root's LUKS UUID from its device"]:::step
    n52{{"Refuse a root LUKS UUID that blkid doesn't confirm"}}:::refuse
    n53["Read the kernels' arguments"]:::step
    n54["Make the initramfs open only the root's LUKS volume"]:::step
    n55["Make the initramfs assemble only the root's array"]:::step
    n56["Create libvirt's drop-in folders"]:::step
    n57["Start libvirt only after the volume groups' devices are there"]:::step
    n58["Remove libvirt's start order without volume groups"]:::step
    n59["List the files in /etc/luks"]:::step
    n60[/"Report files in /etc/luks that no volume group uses"/]:::inform
  end
  n1 --> n2
  n2 -->|"not a dry run"| n3
  n3 -->|"not a dry run"| n5
  n5 --> n7
  n7 --> n8
  n8 --> n9
  n9 --> n10
  n10 --> n11
  n11 --> n12
  n12 --> n13
  n13 --> n14
  n14 --> n15
  n15 --> n16
  n16 --> n17
  n17 --> n18
  n18 --> n19
  n19 --> n20
  n20 --> n21
  n21 --> n22
  n22 --> n23
  n23 --> n24
  n24 --> n25
  n25 --> n26
  n26 --> n27
  n27 --> n28
  n28 --> n29
  n29 --> n30
  n30 -->|"not a dry run"| n31
  n31 -->|"not a dry run"| n32
  n32 --> n33
  n33 -->|"not a dry run"| n35
  n35 --> n36
  n36 --> n37
  n37 --> n38
  n38 --> n39
  n39 --> n40
  n40 --> n41
  n41 --> n42
  n42 --> n43
  n43 --> n44
  n44 --> n45
  n45 --> n46
  n46 --> n47
  n47 --> n48
  n48 --> n49
  n49 --> n50
  n50 --> n51
  n51 --> n52
  n52 --> n53
  n53 --> n54
  n54 --> n55
  n55 --> n56
  n56 --> n57
  n57 --> n58
  n58 --> n59
  n59 --> n60
```

## libvirt

From `roles/libvirt/tasks/main.yml`.

```mermaid
flowchart TB
  n1["Enable libvirt's modular daemons, and the read-only socket the libvirt exporter reads"]:::step
  n2["Shut VMs down cleanly when the host does"]:::step
  n3["Run libvirt-guests"]:::step
  n4["List the host's storage pools"]:::step
  n5["Define each storage pool"]:::step
  n6["Start each storage pool"]:::step
  n7["Autostart each storage pool"]:::step
  n1 --> n2
  n2 --> n3
  n3 --> n4
  n4 --> n5
  n5 --> n6
  n6 --> n7
```

## network

From `roles/network/tasks/main.yml`.

The host bridges each cluster's VMs attach to, their VLAN ports on the uplink, and forwarding:
probe, refuse before any change, then the host-wide settings, render, activate inside a NetworkManager
checkpoint, remove what the topology dropped.

```mermaid
flowchart TB
  subgraph p1 ["Read the host's network"]
    n2["Read NetworkManager's devices"]:::step
    n3["Read NetworkManager's profiles"]:::step
    n4["Read NetworkManager's checkpoints"]:::step
    n5["Read the interfaces with their links and addresses"]:::step
    n6["Read the default route"]:::step
    n7["List the physical interfaces"]:::step
    n8["List the role's own profiles on disk"]:::step
    n9["Collect the probe"]:::step
  end
  subgraph p10 ["Refuse before any change"]
    n11["Describe the declared network"]:::step
    n12["Check the host"]:::step
    n13{{"Refuse before any change"}}:::refuse
    n14["Name the uplink for the firewall"]:::step
  end
  n15["Forward IPv4 between the uplink and the way-out bridges, and send no ICMP redirects"]:::step
  n16["Keep br_netfilter from loading, so bridged frames never cross the inet hooks"]:::step
  n17["Create virtqemud's drop-in folder"]:::step
  n18["Start virtqemud, and the VMs it autostarts, once the bridges are up"]:::step
  subgraph p19 ["Write the profiles"]
    n20["Write each bridge's profile"]:::step
    n21["Write each VLAN port's profile"]:::step
    n22["List the profiles this run wrote, and the ones whose files it changed"]:::step
  end
  subgraph p23 ["Activate the profiles inside a checkpoint"]
    n24["Decide from observed state and the profiles this run changed"]:::step
    n25[/"Show what differs and the steps that fix it"/]:::inform
    n26[/"Warn about leftover bridges kept for their ports"/]:::inform
    n27["Load the profiles, which changes no device"]:::step
    subgraph p28 ["Activate inside a checkpoint"]
      n29["Create a checkpoint of every device that deletes new profiles and devices on rollback"]:::step
      n30["Note the checkpoint"]:::step
      subgraph p31 ["Apply and verify, or roll back"]
        n32["Load the profiles"]:::step
        subgraph p33 ["Run each step"]
          n34["Strip the addresses of …"]:::step
          n35["Delete the leftover profile …"]:::step
          n36["Reapply …"]:::step
          n37{{"Refuse to bring up a bridge with ports attached when NetworkManager can't reapply it"}}:::refuse
          n38["Bring up …"]:::step
          n39["Bring up again the VLAN port that bringing up the bridge detached, of …"]:::step
        end
        subgraph p40 ["Verify from a new session"]
          n41["Close the SSH connection, so the next task needs a new session"]:::step
          n42["Open a new session"]:::step
          n43["Read the host's network again"]:::step
          n44["Compare it with the declared network"]:::step
          n45{{"Verify nothing differs and the default route is on the uplink"}}:::refuse
        end
      end
      subgraph p46 ["If a task fails"]
        n47["Roll back to the checkpoint"]:::step
        n48{{"Fail after the rollback"}}:::refuse
      end
      n49["Commit by destroying the checkpoint"]:::step
      n50{{"Fail when the checkpoint was gone"}}:::refuse
    end
  end
  subgraph p51 ["Remove what the topology no longer declares"]
    n52["Remove the role's leftover files"]:::step
  end
  n2 --> n3
  n3 --> n4
  n4 --> n5
  n5 --> n6
  n6 --> n7
  n7 --> n8
  n8 --> n9
  n9 --> n11
  n11 --> n12
  n12 --> n13
  n13 --> n14
  n14 --> n15
  n15 --> n16
  n16 --> n17
  n17 --> n18
  n18 --> n20
  n20 --> n21
  n21 --> n22
  n22 --> n24
  n24 --> n25
  n25 --> n26
  n26 --> n27
  n27 --> n29
  n29 --> n30
  n30 --> n32
  n32 --> n34
  n34 --> n35
  n35 --> n36
  n36 --> n37
  n37 --> n38
  n38 --> n39
  n39 --> n41
  n41 --> n42
  n42 --> n43
  n43 --> n44
  n44 --> n45
  n45 -.->|"a task fails"| n47
  n47 --> n48
  n45 --> n49
  n49 --> n50
  n50 --> n52
```

## nftables

From `roles/nftables/tasks/main.yml`.

```mermaid
flowchart TB
  subgraph p1 ["Remove what earlier names left"]
    n2{{"Refuse an earlier name that isn't one, or is this role's own"}}:::refuse
    n3["Find the firewall units of earlier names"]:::step
    n4["Stop and disable the firewall units of earlier names"]:::step
    n5["Remove the firewall units and the tables' files of earlier names"]:::step
  end
  n6["Create the firewall's folder"]:::step
  n7["Write the firewall's table"]:::step
  n8["Install the firewall's unit"]:::step
  n9["Keep nftables.service off, since its reload flushes every table"]:::step
  n10[/"Say what a dry run can't show before the firewall's unit is installed"/]:::inform
  n11(["End the role in a dry run before the firewall's unit is installed"]):::stop
  n12["Run the firewall"]:::step
  n2 --> n3
  n3 --> n4
  n4 --> n5
  n5 --> n6
  n6 --> n7
  n7 --> n8
  n8 --> n9
  n9 --> n10
  n10 --> n11
  n11 --> n12
```

## api_proxy

From `roles/api_proxy/tasks/main.yml`.

```mermaid
flowchart TB
  n1{{"Refuse a host without its clusters"}}:::refuse
  subgraph p2 ["Run the API proxy"]
    n3["Let HAProxy bind and connect to the API ports and its metrics port"]:::step
    n4["Write HAProxy's config"]:::step
    n5["Run the API proxy"]:::step
  end
  subgraph p6 ["Stop the API proxy"]
    n7["Stop the API proxy"]:::step
    n8["Remove HAProxy's config"]:::step
    n9["Read the local SELinux port labels"]:::step
    n10["Remove the API proxy's SELinux port labels"]:::step
  end
  n1 --> n3
  n3 --> n4
  n4 --> n5
  n5 --> n7
  n7 --> n8
  n8 --> n9
  n9 --> n10
```

## diagnostics

From `roles/diagnostics/tasks/main.yml`.

```mermaid
flowchart TB
  n1["Have atop sample every minute and keep two weeks of logs"]:::step
  n2["Run atop's logging, and its daily log rotation"]:::step
  n1 --> n2
```

## libvirt_exporter

From `roles/libvirt_exporter/tasks/main.yml`.

The exporter's binary comes from autark8s-libvirt-exporter, which the autark8s_repo role installs.

```mermaid
flowchart TB
  n1["Remove the unit settings that overrode upstream's unit"]:::step
  n2["Find upstream's RPM that earlier releases downloaded"]:::step
  n3["Remove upstream's downloaded RPM"]:::step
  n4["Write the libvirt exporter's unit, unprivileged and on localhost only"]:::step
  n5[/"Say what a dry run can't show before the libvirt exporter's unit is written"/]:::inform
  n6(["End the role in a dry run before the libvirt exporter's unit is written"]):::stop
  n7["Run the libvirt exporter"]:::step
  n8["Restart the libvirt exporter now if it changed"]:::step
  n1 --> n2
  n2 --> n3
  n3 --> n4
  n4 --> n5
  n5 --> n6
  n6 --> n7
  n7 --> n8
```

## smartctl_exporter

From `roles/smartctl_exporter/tasks/main.yml`.

The exporter's binary comes from autark8s-smartctl-exporter, which the autark8s_repo role installs.

```mermaid
flowchart TB
  n1["Remove the binary earlier releases copied to /usr/local/bin"]:::step
  n2["Find upstream's release that earlier releases downloaded and unpacked"]:::step
  n3["Remove upstream's downloaded release"]:::step
  n4["Write the smartctl exporter's unit"]:::step
  n5[/"Say what a dry run can't show before the smartctl exporter's unit is written"/]:::inform
  n6(["End the role in a dry run before the smartctl exporter's unit is written"]):::stop
  n7["Run the smartctl exporter"]:::step
  n8["Install the scripts that start SMART self-tests and log their results"]:::step
  n9["Write the self-test and report units"]:::step
  n10["Run the self-test and report timers"]:::step
  n11["Restart the smartctl exporter now if it changed"]:::step
  n1 --> n2
  n2 --> n3
  n3 --> n4
  n4 --> n5
  n5 --> n6
  n6 --> n7
  n7 --> n8
  n8 --> n9
  n9 --> n10
  n10 --> n11
```

## selinux

From `roles/selinux/tasks/main.yml`.

```mermaid
flowchart TB
  n1{{"Refuse a host with SELinux disabled"}}:::refuse
  subgraph p2 ["Find the collectors that run outside their domain"]
    n3["Read each collector's unit"]:::step
    n4["Read the domain each running collector is in"]:::step
    n5["List the collectors that run outside their domain"]:::step
  end
  n6["Restart each collector that runs outside its domain, before enforcing"]:::step
  n7["Find the collectors that still run outside their domain"]:::step
  n8{{"Refuse to enforce while a restarted collector stays outside its domain"}}:::refuse
  n9["Enforce SELinux"]:::step
  n1 --> n3
  n3 --> n4
  n4 --> n5
  n5 --> n6
  n6 --> n7
  n7 --> n8
  n8 --> n9
```

## alloy

From `roles/alloy/tasks/main.yml`.

```mermaid
flowchart TB
  n1{{"Refuse a host without the ingest address or password"}}:::refuse
  n2["Add Grafana's RPM repository"]:::step
  n3[/"Say what a dry run can't show before Grafana's repository is added"/]:::inform
  n4(["End the role in a dry run before Grafana's repository is added"]):::stop
  n5["Install Alloy"]:::step
  n6[/"Say what a dry run can't show before Alloy is installed"/]:::inform
  n7(["End the role in a dry run before Alloy is installed"]):::stop
  n8["Let the alloy group read the audit log"]:::step
  n9["Let the alloy group into the audit log's directory"]:::step
  n10["Give Alloy the ingest password"]:::step
  n11["Write Alloy's config"]:::step
  n12["Run Alloy"]:::step
  n1 --> n2
  n2 --> n3
  n3 --> n4
  n4 --> n5
  n5 --> n6
  n6 --> n7
  n7 --> n8
  n8 --> n9
  n9 --> n10
  n10 --> n11
  n11 --> n12
```

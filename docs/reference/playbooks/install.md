# The install playbook

Erases and installs each host the limit names, from whatever Linux it runs: `--limit` &lt;host&gt;[,&lt;host&gt;...].

This page is generated from `playbooks/install.yml` in the host collection and the task files it runs: their header comments, task names and modules.

## Reading the diagrams

Each diagram runs top to bottom, in the order the tasks run. A check ends the host's run where it stands when it fires; otherwise the run goes on down. An arrow's label is when the next step runs, and a dotted arrow is taken only when a task fails. A box is a block or an included task file.

```mermaid
flowchart TB
  k1["A step"]:::step
  k2[["Runs on your machine"]]:::operator
  k3[/"Only shows something"/]:::inform
  k4>"Halts here unless the run has --yes"]:::halt
  k5{{"Refuses here: the host's run stops with an error"}}:::refuse
  k6(["Stops here: the host's run, or the role, ends without an error"]):::stop
  k1 ~~~ k4
  k2 ~~~ k5
  k3 ~~~ k6
```

## install

From `roles/install/tasks/install_run.yml`.

A read-only observation, the guard and the plan; then, outside `--check`, the jump into the installer, the install and the proof.
Every task is per host: a host that is refused, halts or fails leaves the others to go on.

```mermaid
flowchart TB
  n1{{"Refuse a run that names no host"}}:::refuse
  subgraph p2 ["Observe, judge and install the host"]
    n3[["Create this run's known_hosts file"]]:::operator
    n4[["Read the host's key from the operator's known_hosts"]]:::operator
    n5["Keep the lines known_hosts holds for the host"]:::step
    n6[["Trust the key known_hosts holds for the host, or else the running system's key, for this run only"]]:::operator
    n7["Check every connection of this run against that key, or trust the running system's key on first use"]:::step
    n8[["Check that the server answers with the key known_hosts holds for it"]]:::operator
    n9{{"Refuse a server that answers with another key"}}:::refuse
    n10["Check luks_passphrase against the rules for a passphrase"]:::step
    n11["Describe the host as its host file declares it"]:::step
    n12["Observe the server, read only"]:::step
    n13["Judge the server"]:::step
    subgraph p14 ["Write the kickstart, as the plan shows it"]
      n15["Read the admins' keys"]:::step
      n16["Check this install can write the kickstart for the host"]:::step
      n17["Write the installer's kernel arguments"]:::step
      n18["Write the kickstart without the passphrase"]:::step
    end
    n19[/"Show the plan"/]:::inform
    n20{{"Refuse before any change"}}:::refuse
    n21[/"Stop the dry run here"/]:::inform
    n22>"Halt for a warning unless the run was told yes"]:::halt
    subgraph p23 ["Jump into the installer"]
      n24>"Refuse to jump without this run's guard verdict"]:::halt
      subgraph p25 ["Prepare the jump"]
        n26["Install the tools the server lacks"]:::step
        n27[["Send the kickstart to a folder in the server's memory"]]:::operator
        n28[["Fetch the installer and load it"]]:::operator
        n29["Read the installer's host key"]:::step
        n30{{"Refuse to jump without the installer's host key"}}:::refuse
      end
      subgraph p31 ["If a task fails"]
        n32["Remove the kickstart from the server and unload the installer"]:::step
        n33{{"Say the server is as it was"}}:::refuse
      end
      n34[["Jump into the installer"]]:::operator
      n35["Read whether the connection reached the jump"]:::step
      n36[["See whether the old system still answers"]]:::operator
      subgraph p37 ["Stop when the server did not jump"]
        n38["Remove the kickstart from the server and unload the installer"]:::step
        n39{{"Say the server did not jump"}}:::refuse
      end
      n40[["Trust only the installer's host key from here on"]]:::operator
      n41["Check every connection against the key it must answer with"]:::step
    end
    subgraph p42 ["Follow the install"]
      subgraph p43 ["Wait for the installer's SSH server"]
        n44[["Wait for …"]]:::operator
      end
      n45[["Create the file this run streams the installer's logs into"]]:::operator
      n46[["Stream the installer's logs, starting the stream again whenever it ends"]]:::operator
      subgraph p47 ["Wait for the install"]
        n48["Wait for the install to end"]:::step
      end
      subgraph p49 ["If a task fails"]
        n50["Note that the install did not end in time"]:::step
      end
      n51[["Read how the install ended"]]:::operator
      n52[["Read the new system's host key"]]:::operator
      subgraph p53 ["Stop the stream"]
        n54[["Stop streaming the installer's logs"]]:::operator
      end
      n55[["Read the last lines the installer streamed"]]:::operator
      n56{{"Refuse to reboot a failed install"}}:::refuse
      n57{{"Refuse to reboot an installer that stopped answering"}}:::refuse
      n58{{"Refuse to reboot without the new system's host key"}}:::refuse
      n59[["Let the installer reboot"]]:::operator
      n60[["Trust only the new system's host key from here on"]]:::operator
    end
    subgraph p61 ["Prove the installed system answers"]
      n62["Wait for the installed system"]:::step
      n63["Read what answers"]:::step
      n64[["Write the new host key to known_hosts"]]:::operator
      n65[/"Say what comes next"/]:::inform
    end
  end
  subgraph p66 ["Always, at the end"]
    n67["Stop the stream of the installer's logs"]:::step
    n68[["Remove this run's known_hosts file and what it streamed"]]:::operator
  end
  n1 --> n3
  n3 --> n4
  n4 --> n5
  n5 --> n6
  n6 --> n7
  n7 --> n8
  n8 --> n9
  n9 --> n10
  n10 --> n11
  n11 --> n12
  n12 --> n13
  n13 --> n15
  n15 --> n16
  n16 --> n17
  n17 --> n18
  n18 --> n19
  n19 --> n20
  n20 -->|"dry run"| n21
  n21 -->|"not a dry run"| n22
  n22 -->|"not a dry run"| n24
  n24 --> n26
  n26 --> n27
  n27 --> n28
  n28 --> n29
  n29 --> n30
  n30 -.->|"a task fails"| n32
  n32 --> n33
  n30 --> n34
  n34 --> n35
  n35 --> n36
  n36 --> n38
  n38 --> n39
  n39 --> n40
  n40 --> n41
  n41 -->|"not a dry run"| n44
  n44 --> n45
  n45 --> n46
  n46 --> n48
  n48 -.->|"a task fails"| n50
  n48 --> n51
  n51 --> n52
  n52 --> n54
  n54 --> n55
  n55 --> n56
  n56 --> n57
  n57 --> n58
  n58 --> n59
  n59 --> n60
  n60 -->|"not a dry run"| n62
  n62 --> n63
  n63 --> n64
  n64 --> n65
  n65 --> n67
  n67 --> n68
```

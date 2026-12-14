# The project model

How autark8s turns the files of a project into hosts and clusters. The CLI and the checks are built to this model, and a new command or check is judged by it.

## Three kinds of thing

A project holds three kinds of thing. Put in logical terms, the files you write are the axioms, and everything else is entailed by them.

1. **What you state.** The facts of your project: the hosts, clusters, VMs and their disks in `topology/`, the settings in `autark8s.yaml`, and the secrets. You write them by hand, or a command writes them as you could have by hand. A strict schema checks every one.
2. **What follows.** Files derived from what you state, such as a cluster's `cluster-vars.yaml` and `lb-pools.yaml`, its TopoLVM storage classes, and the recipients in `.sops.yaml`.
   - A command writes them, the same way every time, and nobody edits them.
   - A check fails when one no longer matches what you state.
   - When a fact goes, what followed from it goes too.
3. **What acts.** Changes to live hosts and clusters: installing a host, setting it up, applying a cluster's OpenTofu.
   - The dry run shows what would change.
   - `--apply` makes the change, or the yes you give at the prompt.

## What follows from the model

- **A changed project is run again, not repaired.** Edit what you state, then run the command again: it derives the files from the new facts and shows what would change on the hosts and clusters.
- **A command that makes a thing makes all of it.** Every file a new host or cluster needs is written in one run, not in several commands that each write a part.
- **Commands and hand edits work side by side.** A command reads what a person wrote and writes only what a person could have written. The schema is the contract between them.
- **Your own files stay yours.** What a command derives goes in a file of its own, not into a file you edit, so running it again never touches your changes.
- **One rule for a destructive step.** The dry run names it, and `--apply` runs it, nothing more: no typed name, no second force flag.
- **Plain files throughout.** What you state and what follows are files for standard tools, and nothing in them needs a service of ours ([Principles](../README.md#principles)).

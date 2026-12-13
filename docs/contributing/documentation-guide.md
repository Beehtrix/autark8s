# Writing and placing documentation

Where a documentation page goes, which pages the website shows, and how they are named. How to write a runbook, a procedure or a troubleshooting page: [runbook-writing-guide.md](runbook-writing-guide.md). How `web-docs/nav.yaml` works: [web-docs/README.md](../../web-docs/README.md).

## 1. Two audiences

- **People who use autark8s** read the website. Its pages are under `docs/` and `design/`, and `web-docs/nav.yaml` lists them.
- **People who work on autark8s itself** read the repo. Their pages are under `docs/contributing/`, listed in [CONTRIBUTING.md](../../CONTRIBUTING.md), and the website leaves the folder out.

A page for both audiences is written for the people who use autark8s.

## 2. The website's sections

Each section answers one kind of question. Put a page where its reader's question is.

| Section         | Folder                      | A page is                                                                                                                                             | Example                |
| --------------- | --------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------- |
| Quickstart      | `docs/quickstart.md`        | The one path from an empty folder to a first cluster                                                                                                  | Quickstart             |
| Project         | `docs/project/`             | One folder of a project and what its files and keys mean                                                                                              | `topology/`            |
| CLI             | `docs/cli/`                 | One command: `autark8s`, generated from its help, or one of the tools, labelled by its command                                                        | `autark8s`             |
| Playbooks       | `docs/reference/playbooks/` | One host playbook, generated from it and its roles by `scripts/playbook-docs`: what it does and where it can stop                                     | `install`              |
| Capabilities    | `docs/capabilities/`        | One thing a cluster can do, switched on with one or more components through `autark8s add component`, with what it needs from you and how to check it | CI runners             |
| Runbooks        | `docs/runbooks/`            | A goal, and the path to it, written from a real run                                                                                                   | Create a cluster       |
| Procedures      | `docs/procedures/`          | One step that several runbooks share                                                                                                                  | Install a host         |
| Troubleshooting | `docs/troubleshooting/`     | One symptom, and how to find its cause                                                                                                                | The API is unreachable |
| Concepts        | `docs/concepts/`            | A term the other pages use, from outside autark8s or one of its own basic words, explained briefly, with how to tell which applies to your servers    | Consoles               |
| Architecture    | `design/`                   | How a part works and why                                                                                                                              | Secrets                |

Two tests settle most pages:

- **A capability or a runbook?** A capability switches on something a cluster can do. A runbook reaches a goal that changes hosts or clusters, such as one more host or a cluster recreated.
- **A runbook or a procedure?** A procedure is one step that more than one runbook takes. A runbook is the whole path to a goal.
- **A concept or architecture?** Architecture is how a part of autark8s works. A concept is a term its pages assume the reader knows: something outside autark8s, such as a console, or one of its basic words, such as a host.

## 3. What the website leaves out

`exclude` in `web-docs/nav.yaml` lists these:

- `docs/contributing/`: pages for people who work on autark8s itself.
- A runbook with no steps recorded, or a runbook or procedure whose steps have not been run: it stays out until its steps are written and run, and no page on the website links to it. A page whose steps have not been run says so at its top.
- `design/research/`: notes on tools and providers, with their sources.
- `design/assets/`: images and diagrams the pages use.
- `design/plans/`: plans for what is not built yet.

The releases' notes in `docs/releases/` are not in `nav.yaml` either: each is its GitHub release's description, and the website's releases page lists the published releases and links to those.

A page writes `@AUTARK8S_TAG@` where a release's tag goes, never a fixed one. The website puts the tag of the docs it builds in its place, and the latest release's in the docs it builds from `main`. The CLI's reference has it from `cli/gendocs`, which builds the command with the marker as its version.

## 4. Names

- **A file name** is lowercase words joined by `-`, and says what the page is about: `dns-and-certificates.md`, `add-a-host-to-a-cluster.md`.
- **A page's label** is its first `#` heading. A page in CLI is labelled by its command, set with `label:` in `nav.yaml`.
- **A page that moves** after the website has published it keeps its old URL with `was:` in `nav.yaml`, so links to it still work.

## 5. Order

- A section lists its pages in the order a reader takes them: the common case first, then the rest.
- A section ends with a `glob` over its folder, so a new page is on the website even before it is placed in the list.
- A section with an index page (`README.md`) lists every page in a table, with one line on what each is for. A page added to the section gets its row in the same change.

## 6. A capability page

A capability is shipped with autark8s, for adopters to switch on with little effort. Its page opens for a reader deciding whether to use it, then shows how:

1. **One or two sentences** on what it gives you, in the reader's terms, not the parts' names.
2. **Built from:** each project it uses, its name linking to the project's website, with one line on its part.
3. **Use it when** and **Skip it when:** the cases for it, and the honest cases against it.
4. **You need:** what the reader must bring that autark8s cannot, such as an account, a credential, a DNS zone or room on a node, each with the step that uses it.
5. **How it works:** how the parts fit together in a cluster, for the reader who has decided to use it.
6. **The steps,** numbered: add the components with `autark8s add component`, set the settings, write the credentials, then push and check.

## 7. Alternatives to one step

When a step has two or more ways to do it and a reader needs only one, write them as a tab group, the default first. Don't use tabs for steps that follow one another, or for content every reader needs.

````md
<!-- tabs -->

**mise** (default)

```sh
mise use -g github:a-h-i/autark8s
```

**Release archive**

Get the archive from the releases.
<!-- /tabs -->
````

- A tab's label is a bold paragraph; the tab holds everything up to the next label.
- The first tab is the default.
- A tab holds any Markdown.
- GitHub shows the markers as nothing and the tabs as labelled sections, in order.

# Web layout

`nav.yaml` is the layout of the website's documentation. The site reads it at each release tag. It sets which pages the site shows, their order, their labels and their URLs.

`nav.schema.json` in this folder is its JSON Schema. It rejects unknown keys, so a typo fails.

The `web-docs` check keeps it true. It runs with `autark8s-check`, and it fails when `nav.yaml` and the docs disagree.

## Where pages come from

- Pages are Markdown files under `docs/` and `design/`.
- A page that exists only on the website goes under `web-docs/`. It follows the same rules as a page in `docs/`.
- A page's default label is its first `#` heading.
- The release notes in `docs/releases/` are not pages: `nav.yaml` excludes them. Each is its GitHub release's description, and the website's releases page links to those.

## `nav.yaml`

```yaml
index: docs/quickstart.md
sections:
  - label: Quickstart
    pages:
      - page: docs/quickstart.md
        route: quickstart
  - label: Runbooks
    route: runbooks
    index: docs/runbooks/README.md
    pages:
      - docs/runbooks/create-a-cluster.md
      - page: docs/runbooks/add-an-app.md
        label: Add an app
        was: [runbooks/new-app]
      - glob: docs/runbooks/*.md
  - label: Architecture
    route: architecture
    pages:
      - design/bootstrap.md
      - group: Networking
        route: networking
        pages:
          - glob: design/networking/*.md
exclude:
  - docs/contributing/runbook-writing-guide.md
  - design/assets/**
```

### Keys

- `index`: the page the docs open on. It must be a page listed in the file, or a section's `index`.
- `sections`: the sections of the sidebar, in order.
  - `label`: the section's name in the sidebar.
  - `route`: one lowercase segment, the section's URL folder. A section without one has no folder.
  - `index`: a page shown at the section's own URL. Optional. A section with an `index` must have a `route`.
  - `pages`: what the section holds, in order.
- A page is a path, or a `page:` entry with these keys:
  - `page`: the path of the Markdown file.
  - `route`: the last part of its URL, one lowercase segment without `/`. The default is the file name without `.md`, in lower case.
  - `label`: its name in the sidebar. The default is its first `#` heading.
  - `was`: URLs it used to have, as full routes, with no `/` at either end. The site redirects them here.
- `glob`: adds every file the pattern matches, ordered by file name, at its own place in the list. It skips files listed before it or matched by `exclude`. A page listed after a glob that took its file is listed twice, which fails. `*` stays inside a folder. `**` crosses folders.
- `group`: a named set of pages in the sidebar.
  - `route`: a URL folder inside its section. Optional.
  - `index`: a page shown at the group's URL. Optional.
  - `pages`: its pages, as in a section.
- `exclude`: patterns for files that are deliberately not on the site. A `glob` never takes a file it matches. Same patterns as `glob`.

### Routes

- A page's route is its parent's route and its last part, joined with `/`. The parents are the section and the group.
- A section's or group's `index` takes the route of its parent.
- A file appears once. Two pages cannot share a route.
- A `was:` cannot be the route of a live page, and cannot be on two pages.

## The check

`autark8s-check --root . --checks scripts/check.d --only web-docs` fails, and prints each path, when:

- `nav.yaml` is missing, does not parse, or does not match the schema;
- a Markdown file under `docs/` or `design/` is neither listed, nor matched by a `glob`, nor matched by `exclude`;
- a page or an index listed in `nav.yaml` does not exist;
- a file is listed twice, or two pages have the same route;
- a `was:` is the route of a live page or is on two pages;
- the top-level `index` is not a listed page.

When you add a doc, add it to `nav.yaml`, or add a pattern to `exclude`. A folder listed with a `glob` needs nothing.

## `components.yaml`

`components.yaml` names and places every component the reference clusters run. The architecture diagram in the README and the website's component strip both read it. `components.schema.json` is its JSON Schema, and rejects unknown keys.

```yaml
layers:
  - { id: apps, title: Apps, tool: { label: Flux, logo: flux/icon-color.svg } }
fixed:
  host: [{ label: AlmaLinux, logo: almalinux/icon-circle.svg }]
  node: [{ label: Talos Linux, logo: talos/logo.svg }]
logos:
  topolvm/logo.svg: { backing: light }
components:
  lgtm: { label: LGTM stack, layer: apps, logo: grafana/icon.svg }
  metrics-server: { label: metrics-server, layer: services, plumbing: true }
  gateway-api-crds: { hidden: true }
```

### Keys

- `layers`: the rows, top to bottom. `id` is `apps`, `services`, `node` or `host`. `tool` is what applies the row, with an optional `logo`.
- `fixed`: the parts of the `host` and `node` rows. Every host and every node has them, and no kustomization lists them.
- `logos`: how a logo file is drawn. `backing: light` puts a light tile under a dark logo in dark mode. `crop` shows part of the file.
- `components`: one entry per component id.
  - A shown component has a `label`, a `layer` (`apps` or `services`) and an optional `logo`, a path under `design/assets/`. Entries that share a label and a layer show as one.
  - `plumbing: true` marks plumbing: the work that keeps the cluster running. The diagram lists it by label in a muted line under the components of its `layer`.
  - `hidden: true` shows nothing. It needs no other key.

### Ids

A cluster's components are the ids found in `examples/reference/kubernetes/<cluster>/`:

- `controllers/`, `configs/` and `apps/` each have a `kustomization.yaml`. Each entry of its `resources:` and `components:` lists gives an id.
  - An entry that ends in `.yaml` or `.yml` is skipped.
  - A leading `./` is dropped.
  - A path with the segment `autark8s` followed by the segment `controllers`, `configs` or `apps` gives the segment after them: `../../autark8s/controllers/external-dns/provider/route53` is `external-dns`.
  - Any other entry gives its first segment: `platform-monitoring`, `zot`.
  - An id that is empty, `.` or `..`, or holds `:` or `?`, is an error that names the entry: `cannot derive a component id from <entry>`.
- The `components:` of the Flux `Kustomization` in `<cluster>.autark8s.yaml` give their last segment, under the same error: `flux-system/image-automation` is `image-automation`.

### The check

`autark8s-check --root . --checks scripts/check.d --only diagrams` fails when:

- `components.yaml` does not match the schema;
- a cluster deploys an id with no entry, and the message names the id and the cluster;
- a logo file named in the catalogue is missing under `design/assets/`;
- a committed diagram differs from what `scripts/diagrams` generates.

When you add a component to a cluster, add its entry here and run `mise run diagrams`.

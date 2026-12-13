## Changed

- `autark8s admin check:age` now also fails a project whose clusters share an age key or hold an invalid one. Such a project must give each cluster its own key (`autark8s cluster add:age`).

## Fixed

- `autark8s-robot host probe` named a drive by its kernel name (`sda`) when its only `/dev/disk/by-id` links were `wwn-` or `scsi-`, as a SAS disk's are. It now names it by its `wwn-` link, else its `scsi-` link, and fails naming the disk when it has no link at all. A drive that has another link keeps its ID.

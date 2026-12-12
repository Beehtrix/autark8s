## Changed

- `autark8s admin check:age` now also fails a project whose clusters share an age key or hold an invalid one. Such a project must give each cluster its own key (`autark8s cluster add:age`).

# DNS and certificates

Serve a cluster's apps over HTTPS at names in your own DNS zone, with no record or certificate to manage by hand: each route gets its DNS record and its certificate on its own.

**Built from:**

- [Envoy Gateway](https://gateway.envoyproxy.io), an implementation of Kubernetes' Gateway API. It is the cluster's shared Gateway, which the apps autark8s ships attach to.
- [external-dns](https://kubernetes-sigs.github.io/external-dns/). It writes a DNS record for each route.
- [cert-manager](https://cert-manager.io). It gets and renews a certificate from [Let's Encrypt](https://letsencrypt.org) for each name.

**Use it when** a cluster serves anything that people or other systems reach by name. Most clusters do, and [Observability](observability.md) needs it on the cluster that holds the stack.

**Skip it when** a cluster serves nothing outside itself. Such a cluster takes the self-signed issuer and no external-dns (step 1).

**You need:**

- a DNS zone at AWS Route 53 or Azure DNS. The Azure DNS parts have not run against Azure (step 3);
- credentials that may change records in that zone, one for each controller (step 3);
- an email address Let's Encrypt can write to (step 2).

## How it works

- **One Gateway by default:** autark8s gives a cluster one shared Gateway, so its apps are reached, named and given certificates the same way. It is Envoy Gateway's, on addresses from the cluster's load-balancer pool, which come from its vSwitch file ([Topology](../project/topology.md#vswitchesnameyaml-one-per-vswitch)).
- **external-dns** writes the records of the cluster's HTTPRoutes into your DNS zone.
- **cert-manager's** ClusterIssuer `letsencrypt-dns01` proves each name to Let's Encrypt with a TXT record in the same zone, so no name has to be reachable first.
- **An app** brings its own `ListenerSet` and certificate, in a namespace with the label `autark8s.org/gateway-attach: "true"` ([Adding an app](../runbooks/add-an-app.md)).
- **Your own gateways:** the shared Gateway is a default, not the only way in. A cluster can run gateways, ingress controllers and traffic policies of your own beside it, or leave `infra:envoy-gateway` out. The apps autark8s ships attach to the shared Gateway, so a cluster without it reaches them another way.

## 1. Add the parts to the cluster

```sh
autark8s add component <cluster> infra:envoy-gateway
autark8s add component <cluster> infra:external-dns:<provider>
autark8s add component <cluster> infra:cert-manager:<provider>
```

`<provider>` is `route53` or `azure-dns`, the same in both lines. A cluster that serves nothing to the outside takes `infra:cert-manager:selfsigned` and no external-dns. The `dns-provider` check fails a cluster that lists external-dns or the issuer without a provider.

## 2. Set the project's DNS settings

In `kubernetes/settings/dns-vars.yaml`, once for every cluster:

| Key          | Set it to                                                                                                                                                                            | Used by                                                                                |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------- |
| `DNS_DOMAIN` | The name of your zone (`infra.example.com`). The platform's own names are under `<cluster>.<DNS_DOMAIN>`; an app's name is free ([the convention](../../design/ingress.md#5-names)). | external-dns's domain filter, the ingest's default name (`observability.<DNS_DOMAIN>`) |
| `AWS_REGION` | `us-east-1` with Route 53, which is global and whose API is served from there. Unused with Azure DNS.                                                                                | external-dns, the issuer's solver                                                      |
| `ACME_EMAIL` | An address you read: Let's Encrypt writes to it about the account and expiring certificates                                                                                          | The ClusterIssuer `letsencrypt-dns01`                                                  |

- external-dns touches only the records under `<cluster>.<DNS_DOMAIN>`, and marks each with a TXT record that holds the cluster's name. [Adding an app](../runbooks/add-an-app.md) says how a cluster takes a name outside that domain.
- Neither controller is told which zone to use: each finds the zone whose name matches a record's name closest. One zone for every cluster works, and so does a zone per cluster named `<cluster>.<DNS_DOMAIN>`. The credentials decide which zones a cluster can change.
- The issuer uses Let's Encrypt's production host only.

## 3. Write the credentials

Bare metal has no cloud identity for a pod to assume, so each controller signs in with a credential of its own, in a Secret encrypted to the admins and the cluster's key. `autark8s add component` prints each file and its keys. Make the file with empty values, then fill them in:

```sh
autark8s-secret-skeleton --secret <namespace>/<name> <file> <key>...
```

It prints the `sops edit` command. No value passes through your shell history or a plain file.

<!-- tabs -->

**Route 53**

One IAM user per controller, each with an access key, in the keys `access_key_id` and `secret_access_key`.

- **external-dns:** the Secret `external-dns/external-dns-aws`, in `kubernetes/<cluster>/controllers/external-dns-aws.sops.yaml`. The user's policy, with the statement on the zone once per zone the cluster writes:

  ```json
  {
    "Version": "2012-10-17",
    "Statement": [
      {
        "Effect": "Allow",
        "Action": [
          "route53:ChangeResourceRecordSets",
          "route53:ListResourceRecordSets",
          "route53:ListTagsForResources"
        ],
        "Resource": "arn:aws:route53:::hostedzone/<zone id>"
      },
      { "Effect": "Allow", "Action": "route53:ListHostedZones", "Resource": "*" }
    ]
  }
  ```

- **cert-manager:** the Secret `cert-manager/cert-manager-route53`, in `kubernetes/<cluster>/configs/cert-manager-route53.sops.yaml`. The user's policy:

  ```json
  {
    "Version": "2012-10-17",
    "Statement": [
      { "Effect": "Allow", "Action": "route53:GetChange", "Resource": "arn:aws:route53:::change/*" },
      {
        "Effect": "Allow",
        "Action": ["route53:ChangeResourceRecordSets", "route53:ListResourceRecordSets"],
        "Resource": "arn:aws:route53:::hostedzone/<zone id>"
      },
      { "Effect": "Allow", "Action": "route53:ListHostedZonesByName", "Resource": "*" }
    ]
  }
  ```

**Azure DNS**

- **Settings:** `kubernetes/settings/azure-dns-vars.yaml` holds `AZURE_TENANT_ID`, `AZURE_SUBSCRIPTION_ID`, `AZURE_DNS_RESOURCE_GROUP` (the resource group that holds the zones) and `AZURE_DNS_CLIENT_ID` (the service principal's application ID). Only the issuer's solver reads them.
- **external-dns:** the Secret `external-dns/external-dns-azure`, with one key, `azure.json`. Its content is the JSON that external-dns documents for the Azure provider: `tenantId`, `subscriptionId`, `resourceGroup`, `aadClientId` and `aadClientSecret`.
- **cert-manager:** the Secret `cert-manager/cert-manager-azure-dns`, with one key, `client_secret`: the service principal's secret.
- **The zone:** external-dns lists the zones of the resource group and filters them by the domain filter. cert-manager looks up the zone of each name and checks that it is in the resource group. One shared zone and a zone per cluster both work, as long as the zones are in that resource group.
- **Not checked against Azure:** the parts build and render, and the chart accepts their values, but they have not run against Azure DNS. For the roles the service principals need, read the [external-dns Azure tutorial](https://github.com/kubernetes-sigs/external-dns/blob/v0.24.0/docs/tutorials/azure.md) and [cert-manager's Azure DNS page](https://cert-manager.io/docs/configuration/acme/dns01/azuredns/).

<!-- /tabs -->

## 4. Push and check

Commit and push. Once the cluster's `infra-configs` layer is Ready:

```sh
eval "$(autark8s-kubeconfig <cluster>)"
kubectl get clusterissuer letsencrypt-dns01
kubectl -n gateway get gateway
```

The issuer is Ready, and the Gateway has an address from the cluster's pool. [A public address doesn't answer](../troubleshooting/public-address-not-answering.md) covers what can go wrong on the way in.

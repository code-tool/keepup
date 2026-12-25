# keepup

A lightweight Prometheus exporter that collects infrastructure inventory pushed by remote agents - package versions (with end-of-life enrichment) and Kubernetes/Helm deployments - and exposes it as metrics. On demand, it also collects known vulnerabilities (CVEs) for the collected packages from the [NVD](https://nvd.nist.gov/).

> `keepup` is a radar, not a scanner or a monitoring system: it shows what you run, what is ageing and where maintenance time goes. EOL, CVE and hours are estimates for planning, not an audit.

`keepup` holds no state of its own: Redis is both the write buffer and the read source. Agents `PUT` JSON, `keepup` validates and stores it with a TTL, and Prometheus scrapes `/metrics` on demand.

## Contents

- [How it works](#how-it-works)
- [Quick start](#quick-start)
- [Configuration](#configuration)
  - [Package names map](#package-names-map)
- [API](#api)
  - [`PUT /package-version`](#put-package-version)
  - [`PUT /helm-cluster`](#put-helm-cluster)
- [CVE collection](#cve-collection)
- [Metrics](#metrics)
- [Maintenance portfolio](#maintenance-portfolio)
- [Testing](#testing)
- [Deploying with Helm](#deploying-with-helm)
- [Releasing](#releasing)

## How it works

```
 agent(s)                    keepup                        Prometheus
-----------   PUT + token   ---------------------  scrape  --------------
│ pkg-vers│ --------------->│ handler --> Redis │<---------│ /metrics   |
│ helm    │                 │           (TTL)   │          │            │
-----------                 ---------------------          --------------
                                          ▲
                                          │ cve:* (TTL)
                            ---------------------          --------------
                            │ keepup --run cve  │<-------->│ NVD API    │
                            ---------------------          --------------
```

Every data domain follows the same shape:

| Domain | Written by | Redis key | Metric |
|---|---|---|---|
| Package versions | `PUT /package-version` | SHA1 of `{data_center}-{host_ip}-PACKAGE_UUID` | `package_version_info` |
| Kubernetes / Helm | `PUT /helm-cluster` | SHA1 of `{cluster_name}` | `kubernetes_cluster_info` |
| CVEs | `keepup --run cve` | `cve:{cve_id}:{package}:{version}`, `cve_summary:{package}:{version}` | `cve`, `package_cve_count`, `helm_cve_count` |

On each scrape, the collector `SCAN`s all Redis keys for the domain, deserializes every entry, and emits one Prometheus metric per entity - there is no in-memory cache, so every scrape hits Redis directly.

**EOL enrichment**: every `package-version` and `helm-cluster` push is checked against `endoflife.date`, cached in Redis for 7 days under `eol_cache:all_packages`. Products are looked up by the name from the [package names map](#package-names-map) (`eol.package`); packages and charts absent from the map are skipped with the log line `EOL: <package_name> skipping because absent in map` and reported as `newest_version=unknown`, `current_version_eof=false`. The installed version is matched to its release cycle by `major.minor`, falling back to `major` (Debian epoch prefixes like `5:7.0.15-1~deb12u1` are stripped down to `7.0`):

- `current_version_eof` - EOL of the installed cycle: a date, `true`/`false`, or `unknown` if the cycle isn't listed.
- `newest_version` - `major.minor` of the newest release.
- `expired` - `true` once the installed cycle has reached its EOL. An older release that is still supported is not expired.

The EOL cache is rebuilt only on a push when the cache key is missing - not on scrape and not on restart. After changing the package names map, delete the cache by hand so new products are fetched right away:

```bash
redis-cli -n <REDIS_DBNO> DEL eol_cache:all_packages
```

## Quick start

Requires Go and a local Redis instance.

```bash
# run locally - must run from src/ so .env is found
cd src && go run main.go

# collect CVEs once and exit (run in a separate terminal while the server is running)
cd src && go run main.go --run cve

# build a binary
go build -o keepup src/main.go

# build the Docker image
docker build -f docker/Dockerfile -t keepup .
```

The server listens on `LISTEN_PORT` (default `9101` in dev) and exposes:

- `PUT`/`GET /package-version`, `/helm-cluster` - data ingestion & lookup (require `x-api-token`)
- `GET /metrics` - Prometheus scrape endpoint (no auth)
- `GET /healthcheck` - liveness probe

Command-line arguments:

| Command | Result |
|---|---|
| `keepup` | starts the HTTP server |
| `keepup --run cve` | collects CVEs into Redis and exits, see [CVE collection](#cve-collection) |
| `--run <other value>` or extra arguments | exits with `Invalid arguments: [...]` |
| unknown flag (e.g. `--foo`) | exits with an error from Go's `flag` package |

## Configuration

Config is loaded from environment variables. If `APP_ENV` is unset, `keepup` loads `src/.env` (development only). **All fields are required unless a code default is noted** - the app panics at startup if any are missing.

| Variable | Default (`.env`) | Purpose |
|---|---|---|
| `APP_ENV` | `dev` | when unset, triggers `.env` loading |
| `API_TOKEN` | `secret` | value required in the `x-api-token` header on every PUT/GET |
| `LISTEN_PORT` | `9101` | HTTP listen port |
| `REDIS_ADDR` | `127.0.0.1` | Redis host |
| `REDIS_PORT` | `6379` | Redis port |
| `REDIS_DBNO` | `7` | Redis logical DB number |
| `TTL_SECONDS` | `300` | expiry for every stored entry |
| `CVE_TTL_SECONDS` | `43200` | expiry for every stored CVE (`cve:*` keys); code default `43200` |
| `PACKAGE_NAMES` | see [below](#package-names-map) | JSON map of package names for EOL and CVE lookups; replaces the built-in map when set |
| `PORTFOLIO_DIR` | none | optional, directory with maintenance catalogs, enables the [maintenance portfolio](#maintenance-portfolio) metrics when set |

### Package names map

The same product can be named differently by agents, `endoflife.date` and the NVD (e.g. `nginx` vs `f5:nginx_open_source`). `PACKAGE_NAMES` maps every name sent by agents (`package_name` or `chart_name` - both are looked up in the same map) to the name used for each lookup:

```
PACKAGE_NAMES='{
  "debian": {"eol": {"package": "debian"}},
  "nginx":  {"eol": {"package": "nginx"}, "cve": ["f5:nginx_open_source", "f5:nginx"]}
}'
```

The built-in map is `src/packagenames/default.json`. `PACKAGE_NAMES` replaces it as a whole, so list every product you need (Helm: `packageNames`).

- `eol.package` - product name on `endoflife.date`; optional, omit to skip EOL enrichment;
- `cve` - list of NVD `vendor:product` names; optional, omit to skip CVE collection. List every name the product has had: NVD renames products (e.g. `vmware:rabbitmq` -> `broadcom:rabbitmq_server`), and the old name silently stops receiving new CVEs;
- packages absent from the map are skipped by both EOL enrichment and CVE collection (with a log line);
- the map is read once at startup - restart `keepup` to apply changes (and see the EOL cache note in [How it works](#how-it-works)).

## API

All data endpoints require an `x-api-token` header matching `API_TOKEN`, and accept both `PUT` (insert) and `GET` (lookup by `id`).

### `PUT /package-version`

```jsonc
{
  "packages": {
    "debian": "11",
    "mongodb": "7.3",
    "redis": "5:7.0.15-1~deb12u1",
    "mysql": "unknown",
    "host_ip": "101.122.418.4",
    "data_center": "aaa",
    "team": "platform",
    "environment": "prod"
  }
}
```

`host_ip`, `data_center`, `team`, and `environment` are pulled out of the map and stored as entity metadata; every remaining key is treated as a package name -> installed version pair. The version is stored both as sent (`full_version`) and as `major.minor` (`current_version`). Each package is enriched with `current_version_eof`, `newest_version`, and `expired` before being persisted.

### `PUT /helm-cluster`

```jsonc
{
  "cluster_name": "minikube",
  "kube_version": "1.29.0",
  "team": "platform",
  "environment": "non-prod",
  "helm_charts": [
    { "chart_name": "redis", "version": "18.1.5", "namespace": "database" },
    { "chart_name": "keepup", "version": "0.5.0", "namespace": "monitoring" }
  ]
}
```

`environment` (both endpoints) must be `prod` or `non-prod` (case-insensitive); it defaults to `prod` when omitted, and any other value is rejected with `400`.

`team` is case-insensitive and stored in lowercase.

Unlike the other two endpoints, the request body maps directly onto the stored struct (no wrapper key, no field filtering).

### Request logs

Every `PUT` is logged on one line. `WARNING=no-team` marks an empty or `unknown` team:

```
PUT /package-version status=200 WARNING=no-team team="unknown" environment="prod" host_ip="192.0.2.10" data_center="dc1" packages=12 xff="198.51.100.7" remote="192.0.2.1:41512" user_agent="agent/1.0"
```

## CVE collection

CVE collection is a separate run mode: `keepup --run cve` collects CVEs, writes them to Redis and exits. It does not start the HTTP server, so it can run alongside the long-running `keepup`, which serves the `cve` metric from Redis on its usual port. The two processes share nothing but Redis. Run it by hand or on a schedule.

In Kubernetes, the chart runs it as a CronJob. **It works only with an external Redis**: the bundled one is reachable only from inside the keepup pod, so the chart refuses to render `cve.enabled` together with `redis.enabled`.

```yaml
redis:
  enabled: false
redisAddr: redis.example.svc
cve:
  enabled: true
  schedule: "0 */6 * * *"
```

- The job needs outbound access to `services.nvd.nist.gov`.
- A new version gets its CVE metrics after the next run. To run it right away: `kubectl create job --from=cronjob/keepup-cve keepup-cve-manual`.
- Keep `cveTtlSeconds` longer than two schedule intervals, so one failed run doesn't drop the metrics.
- The job fails if any NVD product failed, so failures can be alerted on with kube-state-metrics:

```promql
time() - kube_cronjob_status_last_successful_time{cronjob="keepup-cve"} > 13 * 3600
```

```
Redis (hosts + clusters) --> package -> versions --> NVD products from PACKAGE_NAMES (cve)
  --> NVD CVE API --> match versions locally --> CVEs + CVSS --> Redis cve:* (TTL)
```

1. **Packages** - reads all hosts and clusters from Redis and collects every package/chart name with its versions. Host packages use `full_version` without the Debian epoch and revision (`6:7.4.7-1rl1~bookworm1` -> `7.4.7`), charts use `version`. Entries without a version are skipped.
2. **Products** - names absent from the [package names map](#package-names-map) are skipped with the log line `CVE: <package_name> skipping because absent in map`; names without `cve` are skipped silently.
3. **CVEs** - all CVEs of each `vendor:product` are downloaded from the NVD, whatever the version.
4. **Matching** - every version is checked against the affected version ranges locally. Ranges that end with a date instead of a version are skipped.
5. **Score** - the first `Primary` CVSS metric in the order 4.0, 3.1, 3.0, 2.0, or the first `Secondary` one if there is no `Primary`. A CVE without a score is kept with score `0` and an empty severity.
6. **Save** - after each package, its CVEs are written to `cve:{cve_id}:{package}:{version}`, and the number of CVEs by severity to `cve_summary:{package}:{version}`, both with `CVE_TTL_SECONDS`. The summary is written only if all products of the package were collected.

Errors and limits:

- Requests are paused for 6s to stay within the NVD rate limit; run time depends on the number of products, not versions or hosts.
- Network errors, `403`, `429` and `5xx` are tried 3 times, 30s apart. A product that still fails is skipped, the rest are collected, and the run exits with an error listing the failed products. CVEs from the previous run stay in Redis until their TTL expires.
- Check the log for `NVD has no CVEs for ...` (a wrong name) and for an old `newest published` date (a renamed product).
- An image tag without a patch version is reported as `.0` (`nginx:1.25` -> `1.25.0`), so CVEs fixed in later patches may be listed.
- NVD publishes some CVEs without the affected products (status `Deferred` or `Awaiting Analysis`). They can't be matched, so `0` is not a proof that a version is safe. `ingress-nginx` is not in the map for this reason: about half of its CVEs, including the critical CVE-2025-1974, have no product data. `keda` has only `eol` for the same reason.
- Fixes backported by a distribution without changing the upstream version are not recognized.
- `mysql` covers both Oracle MySQL and Percona Server, so some CVEs may not apply to Percona builds.

## Metrics

| Metric | Labels                                                                                                                                    |
|---|-------------------------------------------------------------------------------------------------------------------------------------------|
| `package_version_info` | `id`, `package_name`, `current_version`, `current_version_eof`, `newest_version`, `expired`, `data_center`, `host_ip`, `team`, `environment` |
| `kubernetes_cluster_info` | `id`, `cluster_name`, `kube_version`, `chart_name`, `chart_version`, `chart_namespace`, `current_version_eof`, `newest_version`, `expired`, `team`, `environment` |
| `cve` | `id`, `package`, `version`, `base_severity`, `base_score` - the value is the CVSS base score |
| `package_cve_count` | `package_name`, `version`, `data_center`, `host_ip`, `team`, `environment`, `severity` - number of CVEs |
| `helm_cve_count` | `chart_name`, `version`, `cluster_name`, `chart_namespace`, `team`, `environment`, `severity` - number of CVEs |

`severity` is `critical`, `high`, `medium`, `low` or `unknown` (no score in NVD). A checked version has all five series, so `0` means NVD lists no CVEs for it, while **no series means the version was not checked**: the package is not in the map, the collection has not run, or one of its NVD products failed or returned nothing.

```promql
package_cve_count{severity="critical", environment="prod"} > 0     # vulnerable hosts
cve{package="redis", version="7.4.7"}                              # what exactly is found
```

Maintenance metrics are listed in [Maintenance portfolio](#maintenance-portfolio).

## Maintenance portfolio

Optional. Each team describes, per kind of object it maintains, how often and how long maintenance takes. `keepup` multiplies these costs by the real object counts from its inventory and reports the team's planned yearly maintenance workload next to its capacity.

One YAML file per team, loaded from `PORTFOLIO_DIR` once at startup (an invalid catalog stops the process):

```yaml
team: team-a              # must match the `team` sent by agents
capacity_days: 60.0       # optional, yearly maintenance capacity
hours_per_day: 8          # optional, default 8
objects:
  - name: mongo replicaset
    environment: prod     # prod | non-prod
    source: package       # package | helm | static
    key: mongodb          # package_name (package) or chart_name (helm)
    maintenances_per_year: 2
    hours_per_object: 0.5
    automation_factor: 1
  - name: sentry
    environment: prod
    source: static        # not visible to keepup - count comes from the catalog
    count: 1
    maintenances_per_year: 4
    hours_per_object: 12
    automation_factor: 1
```

`environment` can be omitted for `package` and `helm`: the entry then applies to both environments, and an entry with an explicit `environment` takes precedence.

### Shared norms

An optional `defaults.yaml` in the same directory holds norms shared by all teams, so the portfolio is built from what agents report and team files list only the differences:

```yaml
capacity_days: 60.0       # optional, for teams that don't set their own
hours_per_day: 8          # optional
objects:                  # package and helm only
  - name: redis
    source: package
    key: redis
    maintenances_per_year: 2
    hours_per_object: 1
    automation_factor: 1
```

```yaml
team: team-a
objects:
  - source: package       # other fields come from defaults.yaml
    key: redis
    hours_per_object: 0.5
exclude:                  # don't count and don't report as uncatalogued
  - source: package
    key: elasticsearch
    environment: prod     # optional, both when omitted
    reason: counted as a static object # optional
```

- a missing field is taken from the team's entry for the same key without `environment`, then from `defaults.yaml`;
- with `defaults.yaml`, every team found in the inventory is reported, even without its own file. Objects without a team go to `unknown`, which gets hours but no capacity;
- without `defaults.yaml`, only teams with a catalog are reported.

### Counting and metrics

Object counts per `team` x `environment`:

- `package` - hosts reporting the package with a known version (not `unknown`/empty);
- `helm` - distinct `cluster` x `namespace` pairs where the chart is installed;
- `static` - objects keepup cannot see and their number is set by hand in the catalog's `count` field.

Unknown fields, unsupported `environment`/`source` values, missing or non-positive costs, duplicate `(source, key, environment)` entries and entries listed in both `objects` and `exclude` are rejected.

| Metric | Labels | Value |
|---|---|---|
| `maintenance_objects` | `team`, `environment`, `object`, `source`, `key`, `norm` (`team` or `default`) | object count |
| `maintenance_hours_annual` | same | `objects x maintenances_per_year x hours_per_object x automation_factor` |
| `maintenance_capacity_hours` | `team`, `catalog` (`team` - has its own file, `default` - has none) | `capacity_days x hours_per_day` |
| `maintenance_uncatalogued_objects` | `team`, `environment`, `source`, `key` | inventory objects of a reported team that match no norm |

```promql
sum by (team, environment) (maintenance_hours_annual) / 8                        # days per year
sum by (team) (maintenance_hours_annual) / on (team) maintenance_capacity_hours  # load, < 1 fits capacity
```

## Testing

Unit tests cover the cve, handler, metrics and portfolio packages against an in-process fake Redis ([`miniredis`](https://github.com/alicebob/miniredis)) - no external services required:

```bash
go test ./...
```

An end-to-end shell script also exercises both endpoints against a running server:

```bash
# start the server first (see Quick start), then:
cd tests/end-to-end && ./run.sh
```

### Local stack (Redis, Prometheus, Grafana)

`tests/end-to-end/docker/` runs Redis, Prometheus and Grafana with Docker Compose, while `keepup` runs on the host (see [Quick start](#quick-start)):

```bash
cd tests/end-to-end/docker && docker compose up -d
```

- Redis - `127.0.0.1:6379`, used by `keepup` from `src/.env`;
- Prometheus - `http://localhost:9090`, scrapes `keepup` on the host at `host.docker.internal:9101`;
- Grafana - `http://localhost:3000`, with the Prometheus datasource and the dashboards `Packages versions`, `Helm Charts Versions` and `CVE` provisioned from `grafana/provisioning/`.

To see data in Grafana, push test data (`./run.sh` above) and, for CVEs, run `cd src && go run main.go --run cve`.

## Deploying with Helm

`charts/keepup/` deploys `keepup` with a Redis sidecar in the same pod (`redis.enabled: true` by default, so no external Redis is required). Key values:

- `apiToken` - auth token agents must send
- `ttlSeconds` - entry expiry
- `ingress.*` - expose the API externally
- `servicemonitor.enabled` - wire up Prometheus scraping automatically
- `portfolio.*` - team maintenance catalogs, see below

```bash
helm install keepup charts/keepup --set apiToken=<your-token>
```

Maintenance catalogs are mounted into `/etc/keepup/portfolio` and enable the portfolio metrics:

```yaml
portfolio:
  enabled: true
  defaults:                 # optional shared norms, rendered as defaults.yaml
    capacity_days: 60.0
    objects: [...]
  teams:                    # rendered into the keepup-portfolio ConfigMap, one <team>.yaml per key
    team-a:
      capacity_days: 60.0
      objects: [...]
  existingConfigMaps: []    # or ConfigMaps managed elsewhere, each with <team>.yaml and/or defaults.yaml keys
```

## Releasing

Pushing a git tag triggers `.github/workflows/build-docker-image.yml`, which builds and pushes the image to `ghcr.io/code-tool/keepup`. The build version is injected via `-ldflags "-X main.buildVersion=..."` and logged at startup.

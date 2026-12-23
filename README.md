# keepup

A lightweight Prometheus exporter that collects infrastructure inventory pushed by remote agents - package versions (with end-of-life enrichment) and Kubernetes/Helm deployments - and exposes it as metrics. On demand, it also collects known vulnerabilities (CVEs) for the collected packages from the [NVD](https://nvd.nist.gov/).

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
| CVEs | `keepup --run cve` | `cve:{cve_id}:{package}:{version}` | `cve` |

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
| `PORTFOLIO_DIR` | none | optional, directory with team maintenance catalogs, enables the [maintenance portfolio](#maintenance-portfolio) metrics when set |

### Package names map

The same product can be named differently by agents, `endoflife.date` and the NVD (e.g. `debian` vs `debian_linux`). `PACKAGE_NAMES` maps every name sent by agents (`package_name` or `chart_name` - both are looked up in the same map) to the name used for each lookup:

```
PACKAGE_NAMES='{
  "debian": {"eol": {"package": "debian"}, "cve": {"package": "debian_linux"}},
  "redis":  {"eol": {"package": "redis"},  "cve": {"package": "redis"}}
}'
```

The built-in map is `src/packagenames/default.json`. `PACKAGE_NAMES` replaces it as a whole, so list every product you need (Helm: `packageNames`).

- `eol.package` - product name on `endoflife.date`; optional, omit to skip EOL enrichment;
- `cve.package` - product name in NVD CPE names; optional, omit to skip CVE collection;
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

Unlike the other two endpoints, the request body maps directly onto the stored struct (no wrapper key, no field filtering).

## CVE collection

CVE collection is a separate run mode: `keepup --run cve` collects CVEs, writes them to Redis and exits. It does not start the HTTP server, so it can run alongside the long-running `keepup`, which serves the `cve` metric from Redis on its usual port. The two processes share nothing but Redis. Run it by hand or on a schedule.

```
Redis (hosts + clusters) --> package -> versions --> names from PACKAGE_NAMES (cve.package)
  --> NVD CPE API --> CPE names --> NVD CVE API --> CVEs + CVSS --> Redis cve:* (TTL)
```

1. **Packages** - reads all hosts and clusters from Redis and collects every package/chart name with its versions. Entries with an empty name or an empty/`unknown` version are skipped.
2. **Names** - each name is replaced by its `cve.package` from the [package names map](#package-names-map). Names absent from the map are skipped with the log line `CVE: <package_name> skipping because absent in map`. Names mapped to the same NVD name are merged with their versions.
3. **CPEs** - for each package and version, the NVD CPE API is queried with `cpe:2.3:*:*:<package>:<version>*`. Deprecated CPE names are replaced by the names they are deprecated by. Products with no CPE in NVD are logged with `No CPE products found` and skipped.
4. **CVEs** - for each CPE name, the NVD CVE API returns its CVEs. The score is taken from the first `Primary` CVSS metric in the order 4.0, 3.1, 3.0, 2.0; a CVE without a `Primary` metric is kept with score `0` and an empty severity.
5. **Save** - duplicates (same CVE ID, package and version) are removed, and every CVE is written to `cve:{cve_id}:{package}:{version}` with `CVE_TTL_SECONDS`. Redis is written only at the end of the run.

Errors and limits:

- NVD requests have a 30s timeout and are paused between calls (5s after a CPE request, 10s after a CVE request) to stay within NVD rate limits, so a full run takes a while.
- Timeouts, `429` and `5xx` responses are retried up to 5 times, 60s apart. Any other error, or the 5th failed attempt, stops the run with a panic. CVEs from the previous run stay in Redis until their TTL expires.
- Agents report versions as `major.minor`, so the CPE match is a prefix match (`<version>*`) and may include CVEs of other patch versions (false positives).
- The `package` label holds the NVD name (e.g. `debian_linux`), not the name sent by agents.

## Metrics

| Metric | Labels                                                                                                                                    |
|---|-------------------------------------------------------------------------------------------------------------------------------------------|
| `package_version_info` | `id`, `package_name`, `current_version`, `current_version_eof`, `newest_version`, `expired`, `data_center`, `host_ip`, `team`, `environment` |
| `kubernetes_cluster_info` | `id`, `cluster_name`, `kube_version`, `chart_name`, `chart_version`, `chart_namespace`, `current_version_eof`, `newest_version`, `expired`, `team`, `environment` |
| `cve` | `id`, `package`, `version`, `base_severity`, `base_score` - the value is the CVSS base score |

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

Object counts per `team` x `environment`:

- `package` - hosts reporting the package with a known version (not `unknown`/empty);
- `helm` - distinct `cluster` x `namespace` pairs where the chart is installed;
- `static` - objects keepup cannot see and their number is set by hand in the catalog's `count` field.

Unknown fields, unsupported `environment`/`source` values, non-positive costs and duplicate `(source, key, environment)` entries are rejected.

| Metric | Labels | Value |
|---|---|---|
| `maintenance_objects` | `team`, `environment`, `object`, `source`, `key` | object count |
| `maintenance_hours_annual` | same | `objects x maintenances_per_year x hours_per_object x automation_factor` |
| `maintenance_capacity_hours` | `team` | `capacity_days x hours_per_day` |
| `maintenance_uncatalogued_objects` | `team`, `environment`, `source`, `key` | inventory objects of a catalogued team that match no entry |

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
  teams:                    # rendered into the keepup-portfolio ConfigMap, one <team>.yaml per key
    team-a:
      capacity_days: 60.0
      objects: [...]
  existingConfigMaps: []    # or ConfigMaps managed elsewhere, each with <team>.yaml keys
```

## Releasing

Pushing a git tag triggers `.github/workflows/build-docker-image.yml`, which builds and pushes the image to `ghcr.io/code-tool/keepup`. The build version is injected via `-ldflags "-X main.buildVersion=..."` and logged at startup.

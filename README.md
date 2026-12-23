# US Mock Data (`mock.shuo.us`)

A lightweight, self-hosted **US test-data toolkit** built as a single zero-CGO Go binary backed by read-only SQLite databases — designed for QA engineers, developers, and insurance/fintech systems (e.g. Guidewire PolicyCenter testing) running on a low-memory VPS (**~10 MB RSS**).

**Live Demo:** [https://mock.shuo.us](https://mock.shuo.us)

---

## Features (4 Built-in Tools)

| Tab | Route | Dataset / Capabilities |
| :--- | :--- | :--- |
| **1. US Address** | `/` | **2,016,988** real US street addresses across all 50 states + DC and **41,977** ZIP codes. Filter by state, city, ZIP, or deterministic `seed`; copy/export as single-line, multiline, JSON, or CSV. |
| **2. ZIP & Area Code** | `/zip`, `/zip/{zip}`, `/areacode/{code}` | **43,576** US ZIP codes, **390** NANPA 3-digit area codes, and **37** IANA timezones. Live local clock + DST awareness via embedded Go `time/tzdata` (including non-DST zones like `America/Phoenix`), reverse area-code lookup, city/state search, and cross-linked real street address samples. |
| **3. US VIN Generator** | `/vin` | **46,044** real NHTSA vehicle templates (**112** makes, **2,358** models, model years **2001–2027**) + **13,074** official vPIC WMIs. Generates 17-character synthetic-serial VINs with valid ISO 3779 Mod-11 check digits (including `'X'`), verified to decode cleanly (`ErrorCode: 0`) on official NHTSA vPIC. |
| **4. VIN Decoder** | `/vin-decoder` | 100% offline ISO 3779 / 49 CFR §565 validator and 5-tier decoder (`exact_vds_plant` → `exact_vds_year` → `vds_only` → `wmi_only` → `algorithm_only`), with automatic check-digit repair (`fixed_vin`), 30-year model-year disambiguation, and ISO 3780 region/country resolution (including US `7F–7Z` expansion). |

### Engineering Highlights

- **Single static Go binary (`CGO_ENABLED=0`)** with embedded frontend (`embed.FS`), automatic SHA-256 `?v=` cache-busting for JS/CSS assets, and embedded `time/tzdata`.
- **Read-only SQLite (`immutable=1`)** with contiguous-ID `O(1)` sampling — no `ORDER BY random()` full scans.
- **Tiny footprint**: serves all three SQLite databases (~188 MB on disk combined) in **~10 MB RAM** on a 2 GB VPS.
- **Production-safe defaults**: per-IP token-bucket rate limiting on `/api/*`, optional `-trust-proxy` header handling, `/healthz` diagnostics, and graceful shutdown.

---

## Quick Start

### 1. Build the Read-Only SQLite Databases (One-Time Offline ETL)

All three ETL scripts use only the Python 3 standard library:

```bash
# 1) US Addresses (~168 MB SQLite, 2.01M real addresses across 50 states + DC)
python scripts/build_db.py \
  --source /data/addressdb/addressdb_autocomplete.sqlite \
  --zips USCities.json \
  --out data/mockaddress.sqlite

# 2) US ZIP Codes, IANA Timezones & NANPA Area Codes (~10.5 MB SQLite)
python scripts/build_zip_db.py \
  --address-db data/mockaddress.sqlite \
  --out data/mockzip.sqlite

# 3) US VIN Templates & vPIC WMI Dictionary (~8.8 MB SQLite, 2001-2027)
python scripts/build_vin_db.py \
  --cmpl-zip data/nhtsa_raw/FLAT_CMPL.zip \
  --vpic-zip data/nhtsa_raw/vPICList_lite_2026_12.plain.zip \
  --out data/mockvin.sqlite
```

> `-vin-db` and `-zip-db` are optional: if omitted or missing, the server still starts cleanly and serves the US Address endpoints.

### 2. Run Locally

```bash
go test ./...

go run ./cmd/server \
  -db data/mockaddress.sqlite \
  -vin-db data/mockvin.sqlite \
  -zip-db data/mockzip.sqlite \
  -addr 127.0.0.1:8080
```

Open [http://127.0.0.1:8080/](http://127.0.0.1:8080/) in your browser.

---

## REST API Overview

All `/api/v1/*` endpoints return JSON and support CORS.

### Health & Metadata
| Method & Path | Description |
| :--- | :--- |
| `GET /healthz` | Service status, uptime, and row counts / versions for Address, VIN, and ZIP databases |
| `GET /api/v1/states` | All 50 states + DC with address counts |
| `GET /api/v1/states/{code}/cities` | Cities and counts in a state |

### US Address
| Method & Path | Description |
| :--- | :--- |
| `GET /api/v1/random` | Random real US addresses (`state`, `city`, `zip`, `count` 1–50, `seed`, `format=json\|csv\|text`) |

### US ZIP, Timezone & Area Code
| Method & Path | Description |
| :--- | :--- |
| `GET /api/v1/zips/{zip}` | ZIP code profile (city, county, state, coords, `zip_type`, live IANA timezone/DST/local time, NANPA `area_codes`, and sample street addresses via `limit`) |
| `GET /api/v1/zip/lookup?q=...` | Unified lookup by 5-digit ZIP, 3-digit area code, or city/state (`state`, `limit`) |
| `GET /api/v1/areacodes` | List all 390 NANPA area codes (optional `state` filter) |
| `GET /api/v1/areacodes/{code}` | Reverse-lookup a 3-digit area code → state, cities, live timezone, and matching ZIP codes |
| `GET /api/v1/timezones` | All 37 US IANA timezones with live local time, UTC offset, and DST status |

### US VIN Generator, Validator & Decoder
| Method & Path | Description |
| :--- | :--- |
| `GET /api/v1/vin/makes` | All 112 makes with template counts and year ranges |
| `GET /api/v1/vin/models?make=...` | Models for a make with counts and year ranges |
| `GET /api/v1/vin/random` | Generate valid synthetic-serial VINs (`make`, `model`, `year`, `year_from`, `year_to`, `vehicle_type`, `count` 1–50, `seed`) |
| `GET /api/v1/vin/validate/{vin}` | Pure ISO 3779 validation + `expected_check_digit` & `fixed_vin` auto-repair |
| `GET /api/v1/vin/decode/{vin}` | Full validation + 5-tier offline vehicle decode (make, model, year, body class, manufacturer, country) |

### Quick `curl` Examples

```bash
# Random California address (deterministic with seed)
curl "https://mock.shuo.us/api/v1/random?state=CA&count=1&seed=42"

# ZIP code with live timezone, DST, area codes, and sample addresses
curl "https://mock.shuo.us/api/v1/zips/90210?limit=2"

# Reverse lookup a 3-digit US area code
curl "https://mock.shuo.us/api/v1/areacodes/415?limit=5"

# Generate 2 valid 2020+ Honda VINs
curl "https://mock.shuo.us/api/v1/vin/random?make=HONDA&year_from=2020&count=2&seed=42"

# Validate & auto-fix a VIN with an invalid check digit
curl "https://mock.shuo.us/api/v1/vin/validate/1HGEM22945L000001"
```

---

## CLI Flags & Environment Variables

| Flag | Env Var | Default | Description |
| :--- | :--- | :--- | :--- |
| `-db` | `DB_PATH` | `data/mockaddress.sqlite` | Path to US address SQLite database |
| `-vin-db` | `VIN_DB_PATH` | `""` | Optional path to US VIN SQLite database |
| `-zip-db` | `ZIP_DB_PATH` | `""` | Optional path to US ZIP / Area Code SQLite database |
| `-addr` | `LISTEN_ADDR` | `:8080` | HTTP listen address (e.g. `127.0.0.1:5232`) |
| `-cache-mb` | `CACHE_MB` | `32` | SQLite page cache (MB) for address DB |
| `-vin-cache-mb` | `VIN_CACHE_MB` | `8` | SQLite page cache (MB) for VIN DB |
| `-zip-cache-mb` | `ZIP_CACHE_MB` | `8` | SQLite page cache (MB) for ZIP DB |
| `-rate` | `RATE_LIMIT_PER_MIN` | `600` | Per-IP `/api/*` requests per minute (`0` disables) |
| `-trust-proxy` | `TRUST_PROXY` | `false` | Trust `X-Real-IP` / `X-Forwarded-For` from reverse proxy |

---

## Project Structure

```text
.
├── cmd/server/           # Go HTTP server entrypoint
├── internal/
│   ├── api/              # REST handlers, rate limiter, SPA & SEO routes
│   ├── format/           # Address normalization & formatting
│   ├── store/            # Read-only US address SQLite store
│   ├── vin/              # Pure ISO 3779 / 3780 VIN engine
│   ├── vinstore/         # Read-only NHTSA VIN template & WMI store
│   └── zipstore/         # Read-only ZIP, NANPA area code & live IANA timezone store
├── web/                  # Embedded SPA frontend (HTML/CSS/JS + SHA-256 asset hashing)
├── scripts/
│   ├── build_db.py       # US Address SQLite ETL
│   ├── build_zip_db.py   # US ZIP / Timezone / Area Code SQLite ETL
│   ├── build_vin_db.py   # NHTSA ODI + vPIC VIN SQLite ETL
│   └── build.sh          # Local + Linux amd64 cross-compilation
├── data/                 # Quality reports (*_quality_report.json); *.sqlite ignored by git
├── deploy/               # systemd unit and Nginx reverse-proxy examples
└── docs/DEPLOY.md        # Detailed build & VPS deployment guide
```

---

## Upstream Data Sources

1. **US Street Addresses — Netsyms Technologies Address Database 2023**
   - Source: National Address Database (NAD v14) + OpenAddresses, cleaned with U.S. Census geocoder ([Reddit announcement](https://www.reddit.com/r/selfhosted/comments/16hfsf8/i_built_a_database_of_us_street_addresses_for/)).
   - `addressdb_autocomplete.sqlite.zip` SHA-256: `89152798543ebdd5fadf8a6a4cc47d835985e96531260fb3872581f9e4796580`
   - `addressdb_geo.sqlite.zip` SHA-256: `eafe385373e8fbc812e233d045af6c1df61b323c3f19070da63d8bf70948bebc`
2. **US ZIP Coordinates & Counties — `millbj92/US-Zip-Codes-JSON`**
   - Source: [github.com/millbj92/US-Zip-Codes-JSON](https://github.com/millbj92/US-Zip-Codes-JSON) (`USCities.json`)
3. **US ZIP Timezones & NANPA Area Codes — `seanpianka/Zipcodes` (MIT)**
   - Source: [github.com/seanpianka/Zipcodes](https://github.com/seanpianka/Zipcodes) (`crates/zipcodes/src/zips.json.bz2`)
4. **US Vehicle VIN Templates & WMI Dictionary — NHTSA (US Public Domain)**
   - ODI Complaints (`FLAT_CMPL.zip`) & vPIC Database (`vPICList_lite_*.plain.zip`) from [static.nhtsa.gov](https://static.nhtsa.gov/) / [vpic.nhtsa.dot.gov](https://vpic.nhtsa.dot.gov/).

---

## Deployment

See [docs/DEPLOY.md](docs/DEPLOY.md) for cross-compilation, `systemd` service setup, and reverse proxy configuration.

## Disclaimer

All generated addresses, VINs, and lookup records are derived from public datasets with synthetic serial numbers and are intended **strictly for software testing, QA automation, and demos**. Do not use them for real mailing, vehicle registration, or identity purposes.

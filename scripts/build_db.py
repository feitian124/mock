#!/usr/bin/env python3
"""Build the compact, read-only mock address SQLite database.

Inputs:
  - addressdb_autocomplete.sqlite  (full ~130M-row source DB, read-only)
  - USCities.json                  (zip -> city/state/county/lat/lng)

Output:
  - data/mockaddress.sqlite
  - data/quality_report.json

Design:
  * Keep only the 50 states + DC.
  * Deterministic hash sampling of the source table (no ORDER BY random()).
  * Guarantee that every ZIP present in the source is represented by at least
    one sampled row.
  * Final addresses are re-numbered so ids are contiguous per state, which
    lets the service pick a uniformly random row within a state in O(1).
  * ZIP metadata (county, lat/lng) is joined at query time from `zipcodes`
    so missing ZIP metadata never breaks address generation.
"""
from __future__ import annotations

import argparse
import json
import math
import os
import sqlite3
import sys
import time
from collections import Counter

STATES = [
    "AL", "AK", "AZ", "AR", "CA", "CO", "CT", "DE", "DC", "FL", "GA", "HI",
    "ID", "IL", "IN", "IA", "KS", "KY", "LA", "ME", "MD", "MA", "MI", "MN",
    "MS", "MO", "MT", "NE", "NV", "NH", "NJ", "NM", "NY", "NC", "ND", "OH",
    "OK", "OR", "PA", "RI", "SC", "SD", "TN", "TX", "UT", "VT", "VA", "WA",
    "WV", "WI", "WY",
]
STATE_SET = set(STATES)


def log(msg: str) -> None:
    print(f"[{time.strftime('%H:%M:%S')}] {msg}", flush=True)


def pick_multiplier(stride: int) -> int:
    """Pick a large odd multiplier coprime with stride for hash sampling."""
    base = 2654435761
    if stride <= 1:
        return base
    m = base
    while math.gcd(m, stride) != 1:
        m += 2
    return m


def quote_list(items) -> str:
    return ",".join("'" + s.replace("'", "''") + "'" for s in items)


def open_source(path: str) -> sqlite3.Connection:
    con = sqlite3.connect(f"file:{path}?mode=ro", uri=True)
    con.execute("PRAGMA cache_size=-65536")  # 64 MB
    return con


def to_float(v):
    if v is None:
        return None
    s = str(v).strip()
    if not s:
        return None
    try:
        return float(s)
    except ValueError:
        return None


def load_zipcodes(json_path: str):
    with open(json_path, encoding="utf-8") as fh:
        rows = json.load(fh)
    by_zip: dict[str, dict] = {}
    skipped_state = 0
    bad_zip = 0
    for r in rows:
        state = str(r.get("state", "")).strip().upper()
        zip_raw = str(r.get("zip_code", "")).strip()
        if state not in STATE_SET:
            skipped_state += 1
            continue
        if not zip_raw.isdigit() or len(zip_raw) > 5:
            bad_zip += 1
            continue
        zip5 = zip_raw.zfill(5)
        if zip5 in by_zip:
            continue
        by_zip[zip5] = {
            "zip": zip5,
            "city": str(r.get("city", "")).strip(),
            "state": state,
            "county": str(r.get("county", "")).strip(),
            "latitude": to_float(r.get("latitude")),
            "longitude": to_float(r.get("longitude")),
        }
    return by_zip, {"json_rows": len(rows), "skipped_non_allowed_state": skipped_state, "bad_zip": bad_zip}


def build(args) -> None:
    t0 = time.time()
    out_path = os.path.abspath(args.out)
    tmp_path = out_path + ".tmp"
    report_path = os.path.join(os.path.dirname(out_path), "quality_report.json")
    os.makedirs(os.path.dirname(out_path), exist_ok=True)
    if os.path.exists(tmp_path):
        os.remove(tmp_path)

    log(f"source: {args.source} ({os.path.getsize(args.source) / 1e9:.2f} GB)")
    if not os.path.exists(args.source):
        sys.exit(f"source not found: {args.source}")

    src = open_source(args.source)
    tables = [r[0] for r in src.execute("SELECT name FROM sqlite_master WHERE type='table'")]
    log(f"source tables: {tables}")
    cols = [r[1] for r in src.execute("PRAGMA table_info(addresses)")]
    log(f"source addresses columns: {cols}")

    log("counting source rows by state (full scan)...")
    t = time.time()
    total_src = src.execute("SELECT COUNT(*) FROM addresses").fetchone()[0]
    state_counts = src.execute(
        "SELECT upper(trim(state)) AS s, COUNT(*) FROM addresses GROUP BY 1 ORDER BY 2 DESC"
    ).fetchall()
    allowed_total = sum(c for s, c in state_counts if s in STATE_SET)
    filtered_out = total_src - allowed_total
    log(
        f"source rows={total_src:,} allowed(50 states+DC)={allowed_total:,} "
        f"filtered_out={filtered_out:,} in {time.time() - t:.1f}s"
    )
    log("top source states: " + ", ".join(f"{s}:{c:,}" for s, c in state_counts[:12]))
    other = [(s, c) for s, c in state_counts if s not in STATE_SET]
    if other:
        log(f"non-allowed states present (will be dropped): {other}")

    stride = max(1, round(allowed_total / args.sample))
    mult = pick_multiplier(stride)
    log(f"target sample={args.sample:,} stride={stride} multiplier={mult}")

    out = sqlite3.connect(tmp_path)
    out.execute("PRAGMA journal_mode=OFF")
    out.execute("PRAGMA synchronous=OFF")
    out.execute("PRAGMA temp_store=FILE")
    out.execute("PRAGMA cache_size=-262144")  # 256 MB build cache
    out.execute("ATTACH DATABASE ? AS src", (args.source,))
    out.execute("PRAGMA src.cache_size=-65536")

    log("sampling addresses into staging table...")
    t = time.time()
    out.execute(
        """
        CREATE TABLE _stage (
            number TEXT NOT NULL,
            street TEXT NOT NULL,
            street2 TEXT NOT NULL,
            city TEXT NOT NULL,
            state TEXT NOT NULL,
            zip TEXT NOT NULL,
            source_id INTEGER NOT NULL
        )
        """
    )
    allowed_sql = quote_list(STATES)
    zip_expr = "CASE WHEN length(trim(zipcode)) = 5 THEN trim(zipcode) ELSE printf('%05d', CAST(trim(zipcode) AS INTEGER)) END"
    out.execute(
        f"""
        INSERT INTO _stage(number, street, street2, city, state, zip, source_id)
        SELECT
            trim(number),
            trim(street),
            COALESCE(trim(street2), ''),
            trim(city),
            upper(trim(state)),
            {zip_expr},
            id
        FROM src.addresses
        WHERE upper(trim(state)) IN ({allowed_sql})
          AND trim(zipcode) GLOB '[0-9]*'
          AND length(trim(zipcode)) BETWEEN 3 AND 5
          AND ((id * ?) % ?) = 0
        """,
        (mult, stride),
    )
    out.commit()
    stage_count = out.execute("SELECT COUNT(*) FROM _stage").fetchone()[0]
    log(f"staged {stage_count:,} rows in {time.time() - t:.1f}s")

    # Some states are very sparse in the source (NH has only 148 rows), so a
    # pure 1/N sample would leave them with almost nothing. Top them up.
    topup = {}
    if args.min_per_state and args.min_per_state > 0:
        log(f"topping up states with fewer than {args.min_per_state} rows...")
        t = time.time()
        st_have = dict(out.execute("SELECT state, COUNT(*) FROM _stage GROUP BY state").fetchall())
        for s in STATES:
            have = st_have.get(s, 0)
            if have >= args.min_per_state:
                continue
            need = args.min_per_state - have
            rows = out.execute(
                f"""
                SELECT trim(number), trim(street), COALESCE(trim(street2), ''),
                       trim(city), upper(trim(state)), {zip_expr}, id
                FROM src.addresses
                WHERE upper(trim(state)) = ?
                  AND trim(zipcode) GLOB '[0-9]*'
                  AND length(trim(zipcode)) BETWEEN 3 AND 5
                  AND ((id * ?) % ?) != 0
                  AND id NOT IN (SELECT source_id FROM _stage WHERE state = ?)
                ORDER BY id
                LIMIT ?
                """,
                (s, mult, stride, s, need),
            ).fetchall()
            if rows:
                out.executemany(
                    "INSERT INTO _stage(number, street, street2, city, state, zip, source_id) "
                    "VALUES (?,?,?,?,?,?,?)",
                    rows,
                )
            topup[s] = len(rows)
            log(f"  state {s}: had {have}, topped up with {len(rows)}, now {have + len(rows)}")
        out.commit()
        log(f"state top-up added {sum(topup.values())} rows in {time.time() - t:.1f}s")

    balanced = args.target and not args.no_balance
    log("checking ZIP coverage of the sample...")
    t = time.time()
    source_zips = {
        z.strip().zfill(5)
        for (z,) in src.execute(
            "SELECT DISTINCT zipcode FROM addresses "
            "WHERE zipcode GLOB '[0-9][0-9][0-9][0-9][0-9]'"
        )
    }
    sampled_zips = {r[0] for r in out.execute("SELECT DISTINCT zip FROM _stage")}
    missing = sorted(source_zips - sampled_zips)
    log(f"source zips={len(source_zips):,} sampled zips={len(sampled_zips):,} missing={len(missing):,}")
    added = 0
    if balanced:
        seen = set(sampled_zips)
        for z in missing:
            row = None
            # Query by the bare indexed column; also try the unpadded form in
            # case the source stored a short ZIP such as "501" for "00501".
            for zq in dict.fromkeys((z, z.lstrip("0") or z)):
                row = src.execute(
                    """
                    SELECT trim(number), trim(street), COALESCE(trim(street2), ''),
                           trim(city), upper(trim(state)), trim(zipcode), id
                    FROM addresses
                    WHERE zipcode = ?
                    LIMIT 1
                    """,
                    (zq,),
                ).fetchone()
                if row:
                    break
            if row and row[4] in STATE_SET:
                out.execute(
                    "INSERT INTO _stage(number, street, street2, city, state, zip, source_id) VALUES (?,?,?,?,?,?,?)",
                    (row[0], row[1], row[2], row[3], row[4], row[5].zfill(5), row[6]),
                )
                seen.add(z)
                added += 1
        out.commit()
    log(f"zip coverage backfill: added {added:,} rows in {time.time() - t:.1f}s")

    log("building final addresses table with per-state contiguous ids...")
    t = time.time()
    out.execute(
        """
        CREATE TABLE addresses (
            id INTEGER PRIMARY KEY,
            number TEXT NOT NULL,
            street TEXT NOT NULL,
            street2 TEXT NOT NULL DEFAULT '',
            city TEXT NOT NULL,
            state TEXT NOT NULL,
            zip TEXT NOT NULL,
            source_id INTEGER NOT NULL
        )
        """
    )
    out.execute(
        """
        INSERT INTO addresses(id, number, street, street2, city, state, zip, source_id)
        SELECT ROW_NUMBER() OVER (ORDER BY state, zip, city, number, street, source_id),
               number, street, street2, city, state, zip, source_id
        FROM _stage
        """
    )
    out.execute("DROP TABLE _stage")
    out.commit()
    sample_count = out.execute("SELECT COUNT(*) FROM addresses").fetchone()[0]
    log(f"final addresses: {sample_count:,} rows in {time.time() - t:.1f}s")

    log("building zipcodes table from USCities.json...")
    zips, zip_meta = load_zipcodes(args.zips)
    out.execute(
        """
        CREATE TABLE zipcodes (
            zip TEXT PRIMARY KEY,
            city TEXT NOT NULL,
            state TEXT NOT NULL,
            county TEXT NOT NULL DEFAULT '',
            latitude REAL,
            longitude REAL
        ) WITHOUT ROWID
        """
    )
    out.executemany(
        "INSERT INTO zipcodes(zip, city, state, county, latitude, longitude) VALUES (?,?,?,?,?,?)",
        [(z["zip"], z["city"], z["state"], z["county"], z["latitude"], z["longitude"]) for z in zips.values()],
    )
    out.commit()
    log(f"zipcodes: {len(zips):,} rows (json rows={zip_meta['json_rows']:,}, "
        f"skipped non-allowed state={zip_meta['skipped_non_allowed_state']})")

    out.execute(
        """
        CREATE TABLE state_stats (
            state TEXT PRIMARY KEY,
            count INTEGER NOT NULL,
            min_id INTEGER NOT NULL,
            max_id INTEGER NOT NULL
        ) WITHOUT ROWID
        """
    )
    out.execute(
        """
        INSERT INTO state_stats(state, count, min_id, max_id)
        SELECT state, COUNT(*), MIN(id), MAX(id) FROM addresses GROUP BY state
        """
    )
    bad_ranges = out.execute(
        "SELECT state, count, min_id, max_id FROM state_stats WHERE max_id - min_id + 1 != count"
    ).fetchall()
    if bad_ranges:
        sys.exit(f"non-contiguous state id ranges: {bad_ranges}")

    log("creating indexes / meta...")
    out.execute("CREATE INDEX idx_addresses_state_city ON addresses(state, city)")
    out.execute("CREATE INDEX idx_addresses_zip ON addresses(zip)")
    out.execute("CREATE INDEX idx_zipcodes_state ON zipcodes(state)")

    st_counts = {s: c for s, c in out.execute("SELECT state, count FROM state_stats")}
    built_at = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    db_version = f"{built_at}-{sample_count}"
    meta = {
        "schema_version": "1",
        "db_version": db_version,
        "built_at": built_at,
        "addresses": str(sample_count),
        "zipcodes": str(len(zips)),
        "sample_stride": str(stride),
    }
    out.execute("CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL) WITHOUT ROWID")
    out.executemany("INSERT INTO meta(key, value) VALUES (?,?)", meta.items())
    out.commit()

    log("running VACUUM + ANALYZE...")
    t = time.time()
    out.execute("VACUUM")
    out.execute("ANALYZE main")
    out.commit()
    log(f"vacuum/analyze done in {time.time() - t:.1f}s")

    report = {
        "built_at": built_at,
        "db_version": db_version,
        "source": {
            "path": args.source,
            "total_rows": total_src,
            "allowed_rows_50_states_dc": allowed_total,
            "filtered_out_rows": filtered_out,
            "non_allowed_states": {s: c for s, c in other},
            "state_counts_top": {s: c for s, c in state_counts[:15]},
        },
        "sample": {
            "target": args.sample,
            "stride": stride,
            "rows_staged": stage_count,
            "state_topup": topup,
            "zip_backfill_rows": added,
            "rows_final": sample_count,
            "per_state": st_counts,
        },
        "zips": {
            "json_rows": zip_meta["json_rows"],
            "json_skipped_non_allowed_state": zip_meta["skipped_non_allowed_state"],
            "json_bad_zip": zip_meta["bad_zip"],
            "zipcodes_table": len(zips),
            "source_distinct_zips": len(source_zips),
            "source_zips_with_addresses": len(source_zips) - max(0, len(missing) - added),
            "source_zips_without_any_sample": len(missing) - added,
            "us_cities_zips_with_addresses": out.execute(
                "SELECT COUNT(*) FROM zipcodes z WHERE EXISTS (SELECT 1 FROM addresses a WHERE a.zip = z.zip)"
            ).fetchone()[0],
            "us_cities_zips_total": len(zips),
        },
        "quality": {},
    }

    # Address quality metrics
    q = report["quality"]
    q["street2_nonempty"] = out.execute("SELECT COUNT(*) FROM addresses WHERE street2 <> ''").fetchone()[0]
    q["sample_addresses_with_zip_meta"] = out.execute(
        "SELECT COUNT(*) FROM addresses a JOIN zipcodes z ON z.zip = a.zip"
    ).fetchone()[0]
    q["sample_addresses_zip_meta_city_mismatch"] = out.execute(
        "SELECT COUNT(*) FROM addresses a JOIN zipcodes z ON z.zip = a.zip WHERE upper(z.city) <> a.city"
    ).fetchone()[0]
    q["distinct_cities"] = out.execute("SELECT COUNT(DISTINCT state || '|' || city) FROM addresses").fetchone()[0]
    q["distinct_zips_in_sample"] = out.execute("SELECT COUNT(DISTINCT zip) FROM addresses").fetchone()[0]
    q["empty_states"] = [s for s in STATES if st_counts.get(s, 0) == 0]
    q["min_per_state"] = min((st_counts.get(s, 0), s) for s in STATES)
    q["max_per_state"] = max((st_counts.get(s, 0), s) for s in STATES)
    q["source_states_missing"] = [s for s in STATES if s not in {x for x, _ in state_counts}]
    # Use "main." so the attached 14 GB source database is not checked too.
    q["integrity_check"] = out.execute("PRAGMA main.integrity_check").fetchone()[0]

    out.close()
    src.close()
    os.replace(tmp_path, out_path)
    size_mb = os.path.getsize(out_path) / 1e6
    report["output"] = {"path": out_path, "size_mb": round(size_mb, 1), "build_seconds": round(time.time() - t0, 1)}
    with open(report_path, "w", encoding="utf-8") as fh:
        json.dump(report, fh, indent=2, ensure_ascii=False)
    log(f"done: {out_path} ({size_mb:.1f} MB) in {time.time() - t0:.1f}s; report -> {report_path}")
    log(f"empty states: {q['empty_states']}; missing source states: {q['source_states_missing']}")
    log(f"sample rows={sample_count:,}; zips in sample={q['distinct_zips_in_sample']:,}; "
        f"zip meta coverage={q['sample_addresses_with_zip_meta'] / max(1, sample_count):.2%}")


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--source", default="D:/data/addressdb/addressdb_autocomplete.sqlite")
    ap.add_argument("--zips", default="USCities.json")
    ap.add_argument("--out", default="data/mockaddress.sqlite")
    ap.add_argument("--sample", type=int, default=2_000_000)
    ap.add_argument("--no-balance", action="store_true", help="skip per-zip coverage backfill")
    ap.add_argument("--min-per-state", type=int, default=200,
                    help="top up states with fewer sampled rows than this (e.g. NH)")
    args = ap.parse_args()
    args.target = args.sample
    build(args)


if __name__ == "__main__":
    main()

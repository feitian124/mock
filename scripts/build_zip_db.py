#!/usr/bin/env python3
"""Build compact read-only US ZIP / Timezone / Area Code SQLite DB.

Sources:
  - seanpianka/Zipcodes (MIT license): crates/zipcodes/src/zips.json.bz2
    https://github.com/seanpianka/Zipcodes
  - Optional enrichment from existing data/mockaddress.sqlite (address counts + fallback ZIPs)

Outputs:
  - data/mockzip.sqlite
  - data/zip_quality_report.json
"""

from __future__ import annotations

import argparse
import bz2
import collections
import datetime as dt
import hashlib
import json
import os
import re
import sqlite3
from pathlib import Path
from zoneinfo import ZoneInfo

TZ_FIXUPS = {
    "Napakiak": "America/Anchorage",
}

# States / territories that sit cleanly inside one single IANA timezone.
SINGLE_TZ_STATE = {
    "CA": "America/Los_Angeles",
    "CO": "America/Denver",
    "CT": "America/New_York",
    "DC": "America/New_York",
    "DE": "America/New_York",
    "GA": "America/New_York",
    "HI": "Pacific/Honolulu",
    "IA": "America/Chicago",
    "IL": "America/Chicago",
    "LA": "America/Chicago",
    "MA": "America/New_York",
    "MD": "America/New_York",
    "ME": "America/New_York",
    "MN": "America/Chicago",
    "MO": "America/Chicago",
    "MS": "America/Chicago",
    "MT": "America/Denver",
    "NC": "America/New_York",
    "NH": "America/New_York",
    "NJ": "America/New_York",
    "NM": "America/Denver",
    "NY": "America/New_York",
    "OH": "America/New_York",
    "OK": "America/Chicago",
    "PA": "America/New_York",
    "PR": "America/Puerto_Rico",
    "RI": "America/New_York",
    "SC": "America/New_York",
    "UT": "America/Denver",
    "VA": "America/New_York",
    "VI": "America/St_Thomas",
    "VT": "America/New_York",
    "WA": "America/Los_Angeles",
    "WI": "America/Chicago",
    "WV": "America/New_York",
    "WY": "America/Denver",
    "AZ": "America/Phoenix",
    "AR": "America/Chicago",
    "AL": "America/Chicago",
    "NV": "America/Los_Angeles",
    "GU": "Pacific/Guam",
    "MP": "Pacific/Saipan",
    "AS": "Pacific/Pago_Pago",
}

MILITARY_STATES = {"AA", "AE", "AP"}
ZIP_RE = re.compile(r"^\d{5}$")
AREA_RE = re.compile(r"^\d{3}$")


def norm_text(s: str) -> str:
    return " ".join((s or "").strip().upper().split())


def parse_float(val) -> float | None:
    if val is None or val == "":
        return None
    try:
        f = float(val)
        if f == 0.0:
            return None
        return round(f, 6)
    except (TypeError, ValueError):
        return None


def validate_tz(tz: str) -> str:
    tz = (tz or "").strip()
    if not tz:
        return ""
    tz = TZ_FIXUPS.get(tz, tz)
    try:
        ZoneInfo(tz)
        return tz
    except Exception:
        return ""


def load_address_enrichment(addr_db: Path) -> tuple[dict[str, int], dict[str, dict]]:
    counts: dict[str, int] = {}
    fallback_zips: dict[str, dict] = {}
    if not addr_db.exists():
        return counts, fallback_zips

    conn = sqlite3.connect(f"file:{addr_db.as_posix()}?mode=ro", uri=True)
    try:
        for z, cnt in conn.execute("SELECT zip, COUNT(*) FROM addresses GROUP BY zip"):
            counts[str(z).zfill(5)] = int(cnt)
        for z, city, state, county, lat, lng in conn.execute(
            "SELECT zip, city, state, county, latitude, longitude FROM zipcodes"
        ):
            z5 = str(z).zfill(5)
            fallback_zips[z5] = {
                "zip": z5,
                "city": (city or "").strip(),
                "state": (state or "").strip().upper(),
                "county": (county or "").strip(),
                "lat": lat,
                "lng": lng,
            }
    finally:
        conn.close()
    return counts, fallback_zips


def build_db(src_bz2: Path, addr_db: Path, out_db: Path, report_path: Path) -> None:
    raw = json.loads(bz2.open(src_bz2, "rt", encoding="utf-8").read())
    addr_counts, fallback_zips = load_address_enrichment(addr_db)

    records: dict[str, dict] = {}
    county_tz_votes: dict[tuple[str, str], collections.Counter] = collections.defaultdict(
        collections.Counter
    )
    city_tz_votes: dict[tuple[str, str], collections.Counter] = collections.defaultdict(
        collections.Counter
    )
    city_ac_votes: dict[tuple[str, str], collections.Counter] = collections.defaultdict(
        collections.Counter
    )

    invalid_tz_fixed = 0
    for item in raw:
        z = str(item.get("zip_code") or "").strip().zfill(5)
        if not ZIP_RE.match(z):
            continue
        state = (item.get("state") or "").strip().upper()
        city = (item.get("city") or "").strip()
        county = (item.get("county") or "").strip()
        orig_tz = (item.get("timezone") or "").strip()
        tz = validate_tz(orig_tz)
        if orig_tz and orig_tz != tz:
            invalid_tz_fixed += 1

        acs = sorted(
            {
                str(c).strip()
                for c in (item.get("area_codes") or [])
                if AREA_RE.match(str(c).strip())
            }
        )
        acc_cities = [
            c.strip()
            for c in (item.get("acceptable_cities") or [])
            if isinstance(c, str) and c.strip()
        ]
        lat = parse_float(item.get("lat"))
        lng = parse_float(item.get("long"))
        # Fallback to mockaddress coordinates if missing
        if (lat is None or lng is None) and z in fallback_zips:
            if lat is None:
                lat = fallback_zips[z]["lat"]
            if lng is None:
                lng = fallback_zips[z]["lng"]

        rec = {
            "zip": z,
            "zip_type": (item.get("zip_code_type") or "STANDARD").strip().upper(),
            "active": 1 if item.get("active", True) else 0,
            "city": city,
            "city_norm": norm_text(city),
            "acceptable_cities": acc_cities,
            "acceptable_norm": "|".join(norm_text(c) for c in acc_cities),
            "state": state,
            "county": county,
            "county_norm": norm_text(county),
            "timezone": tz,
            "area_codes": acs,
            "lat": lat,
            "lng": lng,
            "address_count": addr_counts.get(z, 0),
        }
        records[z] = rec

        if tz and state:
            if county:
                county_tz_votes[(state, norm_text(county))][tz] += 1
            if city:
                city_tz_votes[(state, norm_text(city))][tz] += 1
        if acs and state and city:
            for c in acs:
                city_ac_votes[(state, norm_text(city))][c] += 1

    # Merge any extra ZIPs from mockaddress.sqlite not in zips.json.bz2
    added_from_addr_db = 0
    for z, fb in fallback_zips.items():
        if z in records or not ZIP_RE.match(z):
            continue
        state = fb["state"]
        city = fb["city"]
        county = fb["county"]
        records[z] = {
            "zip": z,
            "zip_type": "STANDARD",
            "active": 1,
            "city": city,
            "city_norm": norm_text(city),
            "acceptable_cities": [],
            "acceptable_norm": "",
            "state": state,
            "county": county,
            "county_norm": norm_text(county),
            "timezone": "",
            "area_codes": [],
            "lat": fb["lat"],
            "lng": fb["lng"],
            "address_count": addr_counts.get(z, 0),
        }
        added_from_addr_db += 1

    # Infer missing timezones conservatively (never for military AA/AE/AP)
    tz_inferred = 0
    ac_inferred = 0
    for rec in records.values():
        st = rec["state"]
        if st in MILITARY_STATES:
            continue
        if not rec["timezone"]:
            tz = ""
            if rec["city_norm"] and city_tz_votes.get((st, rec["city_norm"])):
                tz = city_tz_votes[(st, rec["city_norm"])].most_common(1)[0][0]
            elif rec["county_norm"] and county_tz_votes.get((st, rec["county_norm"])):
                tz = county_tz_votes[(st, rec["county_norm"])].most_common(1)[0][0]
            elif st in SINGLE_TZ_STATE:
                tz = SINGLE_TZ_STATE[st]
            if tz:
                rec["timezone"] = tz
                tz_inferred += 1
        if not rec["area_codes"] and rec["city_norm"]:
            votes = city_ac_votes.get((st, rec["city_norm"]))
            if votes:
                # Only borrow city's most common area codes (up to 3)
                rec["area_codes"] = sorted([c for c, _ in votes.most_common(3)])
                ac_inferred += 1

    # Precompute area_code_stats & timezone_stats
    ac_zips: dict[str, list[dict]] = collections.defaultdict(list)
    tz_zips: dict[str, list[dict]] = collections.defaultdict(list)
    for rec in records.values():
        for c in rec["area_codes"]:
            ac_zips[c].append(rec)
        if rec["timezone"]:
            tz_zips[rec["timezone"]].append(rec)

    out_db.parent.mkdir(parents=True, exist_ok=True)
    tmp_db = out_db.with_suffix(".sqlite.tmp")
    if tmp_db.exists():
        tmp_db.unlink()

    conn = sqlite3.connect(tmp_db)
    try:
        conn.executescript(
            """
            PRAGMA journal_mode = OFF;
            PRAGMA synchronous = OFF;
            PRAGMA temp_store = MEMORY;
            PRAGMA page_size = 4096;

            CREATE TABLE meta (
                key   TEXT PRIMARY KEY,
                value TEXT NOT NULL
            );

            CREATE TABLE zips (
                zip               TEXT PRIMARY KEY,
                zip_type          TEXT NOT NULL,
                active            INTEGER NOT NULL,
                city              TEXT NOT NULL,
                city_norm         TEXT NOT NULL,
                acceptable_cities TEXT NOT NULL,
                acceptable_norm   TEXT NOT NULL,
                state             TEXT NOT NULL,
                county            TEXT NOT NULL,
                county_norm       TEXT NOT NULL,
                timezone          TEXT NOT NULL,
                area_codes        TEXT NOT NULL,
                latitude          REAL,
                longitude         REAL,
                address_count     INTEGER NOT NULL DEFAULT 0
            );

            CREATE TABLE zip_area_codes (
                area_code TEXT NOT NULL,
                zip       TEXT NOT NULL,
                PRIMARY KEY (area_code, zip)
            ) WITHOUT ROWID;

            CREATE TABLE area_code_stats (
                area_code        TEXT PRIMARY KEY,
                zip_count        INTEGER NOT NULL,
                states           TEXT NOT NULL,
                primary_state    TEXT NOT NULL,
                primary_city     TEXT NOT NULL,
                top_cities       TEXT NOT NULL,
                timezones        TEXT NOT NULL,
                primary_timezone TEXT NOT NULL
            );

            CREATE TABLE timezone_stats (
                timezone   TEXT PRIMARY KEY,
                zip_count  INTEGER NOT NULL,
                states     TEXT NOT NULL,
                top_cities TEXT NOT NULL
            );
            """
        )

        sorted_zips = sorted(records.values(), key=lambda r: r["zip"])
        conn.executemany(
            """
            INSERT INTO zips (
                zip, zip_type, active, city, city_norm, acceptable_cities, acceptable_norm,
                state, county, county_norm, timezone, area_codes, latitude, longitude, address_count
            ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
            """,
            [
                (
                    r["zip"],
                    r["zip_type"],
                    r["active"],
                    r["city"],
                    r["city_norm"],
                    "|".join(r["acceptable_cities"]),
                    r["acceptable_norm"],
                    r["state"],
                    r["county"],
                    r["county_norm"],
                    r["timezone"],
                    ",".join(r["area_codes"]),
                    r["lat"],
                    r["lng"],
                    r["address_count"],
                )
                for r in sorted_zips
            ],
        )

        ac_pairs = []
        for r in sorted_zips:
            for c in r["area_codes"]:
                ac_pairs.append((c, r["zip"]))
        conn.executemany(
            "INSERT INTO zip_area_codes (area_code, zip) VALUES (?, ?)", ac_pairs
        )

        ac_stats_rows = []
        for code in sorted(ac_zips):
            zlist = ac_zips[code]
            state_ctr = collections.Counter(r["state"] for r in zlist if r["state"])
            tz_ctr = collections.Counter(r["timezone"] for r in zlist if r["timezone"])
            # Weight cities by ZIP count + sampled addresses to surface real major cities first
            city_score: dict[tuple[str, str], int] = collections.Counter()
            for r in zlist:
                if r["city"] and r["state"]:
                    city_score[(r["city"], r["state"])] += 100 + min(r["address_count"], 500)
            top_cities = [f"{c}, {st}" for (c, st), _ in city_score.most_common(8)]
            primary_state = state_ctr.most_common(1)[0][0] if state_ctr else ""
            primary_city = city_score.most_common(1)[0][0][0] if city_score else ""
            primary_tz = tz_ctr.most_common(1)[0][0] if tz_ctr else ""
            states_ordered = [st for st, _ in state_ctr.most_common()]
            tzs_ordered = [tz for tz, _ in tz_ctr.most_common()]
            ac_stats_rows.append(
                (
                    code,
                    len(zlist),
                    ",".join(states_ordered),
                    primary_state,
                    primary_city,
                    "|".join(top_cities),
                    ",".join(tzs_ordered),
                    primary_tz,
                )
            )
        conn.executemany(
            """
            INSERT INTO area_code_stats (
                area_code, zip_count, states, primary_state, primary_city,
                top_cities, timezones, primary_timezone
            ) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
            """,
            ac_stats_rows,
        )

        tz_stats_rows = []
        for tz in sorted(tz_zips):
            zlist = tz_zips[tz]
            state_ctr = collections.Counter(r["state"] for r in zlist if r["state"])
            city_score: dict[tuple[str, str], int] = collections.Counter()
            for r in zlist:
                if r["city"] and r["state"]:
                    city_score[(r["city"], r["state"])] += 100 + min(r["address_count"], 500)
            top_cities = [f"{c}, {st}" for (c, st), _ in city_score.most_common(6)]
            states_ordered = [st for st, _ in state_ctr.most_common()]
            tz_stats_rows.append(
                (tz, len(zlist), ",".join(states_ordered), "|".join(top_cities))
            )
        conn.executemany(
            """
            INSERT INTO timezone_stats (timezone, zip_count, states, top_cities)
            VALUES (?, ?, ?, ?)
            """,
            tz_stats_rows,
        )

        conn.executescript(
            """
            CREATE INDEX idx_zips_state_city ON zips(state, city_norm);
            CREATE INDEX idx_zips_city_norm ON zips(city_norm);
            CREATE INDEX idx_zips_county_norm ON zips(county_norm);
            CREATE INDEX idx_zips_timezone ON zips(timezone);
            CREATE INDEX idx_ac_stats_state ON area_code_stats(primary_state, area_code);
            """
        )

        now_iso = dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
        db_version = f"{now_iso}-{len(sorted_zips)}"
        meta_rows = [
            ("db_version", db_version),
            ("built_at", now_iso),
            ("source", "seanpianka/Zipcodes (MIT) + USAddress mockaddress.sqlite"),
            ("zip_count", str(len(sorted_zips))),
            ("area_code_count", str(len(ac_stats_rows))),
            ("timezone_count", str(len(tz_stats_rows))),
        ]
        conn.executemany("INSERT INTO meta (key, value) VALUES (?, ?)", meta_rows)
        conn.commit()
        conn.execute("ANALYZE")
        conn.execute("VACUUM")
        chk = conn.execute("PRAGMA integrity_check").fetchone()[0]
        if chk != "ok":
            raise RuntimeError(f"SQLite integrity_check failed: {chk}")
    finally:
        conn.close()

    os.replace(tmp_db, out_db)

    sha = hashlib.sha256(out_db.read_bytes()).hexdigest()
    size_bytes = out_db.stat().st_size

    with_tz = sum(1 for r in sorted_zips if r["timezone"])
    with_ac = sum(1 for r in sorted_zips if r["area_codes"])
    with_addr = sum(1 for r in sorted_zips if r["address_count"] > 0)

    report = {
        "db_version": db_version,
        "built_at": now_iso,
        "source": "seanpianka/Zipcodes (MIT license, zips.json.bz2)",
        "output": {
            "filename": out_db.name,
            "size_bytes": size_bytes,
            "size_mb": round(size_bytes / (1024 * 1024), 2),
            "sha256": sha,
            "integrity_check": "ok",
        },
        "counts": {
            "total_zips": len(sorted_zips),
            "source_zips": len(raw),
            "added_from_mockaddress": added_from_addr_db,
            "with_timezone": with_tz,
            "with_area_codes": with_ac,
            "with_sampled_addresses": with_addr,
            "distinct_area_codes": len(ac_stats_rows),
            "distinct_timezones": len(tz_stats_rows),
            "invalid_tz_fixed": invalid_tz_fixed,
            "tz_inferred": tz_inferred,
            "area_codes_inferred": ac_inferred,
        },
        "top_timezones": [
            {"timezone": tz, "zip_count": cnt}
            for tz, cnt in sorted(
                ((k, len(v)) for k, v in tz_zips.items()), key=lambda x: -x[1]
            )[:12]
        ],
    }
    report_path.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(report, indent=2))


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--src", type=Path, default=Path("data/zip_raw/zips.json.bz2"))
    ap.add_argument("--addr-db", type=Path, default=Path("data/mockaddress.sqlite"))
    ap.add_argument("--out", type=Path, default=Path("data/mockzip.sqlite"))
    ap.add_argument("--report", type=Path, default=Path("data/zip_quality_report.json"))
    args = ap.parse_args()
    build_db(args.src, args.addr_db, args.out, args.report)


if __name__ == "__main__":
    main()

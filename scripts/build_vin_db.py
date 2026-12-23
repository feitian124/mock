#!/usr/bin/env python3
"""Build the compact, read-only US VIN template + WMI SQLite database.

Inputs (official NHTSA public-domain archives):
  - FLAT_CMPL.zip                   (NHTSA ODI consumer complaints; Field 15 = 11-char VIN prefix)
  - vPICList_lite_YYYY_MM.plain.zip (NHTSA vPIC standalone PostgreSQL plain SQL dump)

Outputs:
  - data/mockvin.sqlite
  - data/vin_quality_report.json

Design:
  * Filter strictly to vehicles (PROD_TYPE == 'V') within [min_year, max_year]
    (default 2001..2027, focusing on the recent ~25 model years).
  * Validate every 11-char VIN prefix against ISO 3779 charset (no I, O, Q) and
    49 CFR 565 model-year rules (position 10 matches YEARTXT, and position 7
    follows the digit<=2009 / letter>=2010 disambiguation rule).
  * Aggregate by (prefix8, year_char, plant_char) — dropping the original check
    digit since runtime generation appends a synthetic 6-digit serial and
    recomputes position 9.
  * Join official vPIC WMI metadata (manufacturer, vehicle_type, country) and
    keep the full WMI lookup table for offline VIN decoding fallback.
  * Re-number vin_prefixes ids contiguously per make so O(1) uniform random
    sampling mirrors mockaddress.sqlite.
"""
from __future__ import annotations

import argparse
import io
import json
import os
import re
import sqlite3
import sys
import time
import zipfile
from collections import Counter, defaultdict

VALID_VIN_RE = re.compile(r"^[A-HJ-NPR-Z0-9]{11}$")

# ISO 3779 / 49 CFR 565 30-character model-year cycle (1980..2039).
YEAR_CHARS = "ABCDEFGHJKLMNPRSTVWXY123456789"
YEAR_TO_CHAR: dict[int, str] = {}
for _i, _ch in enumerate(YEAR_CHARS):
    YEAR_TO_CHAR[1980 + _i] = _ch
    YEAR_TO_CHAR[2010 + _i] = _ch

# Normalize noisy ODI vehicle type labels from vPIC into concise display labels.
VTYPE_MAP = {
    "PASSENGER CAR": "Passenger Car",
    "MULTIPURPOSE PASSENGER VEHICLE (MPV)": "SUV / MPV",
    "TRUCK ": "Truck",
    "TRUCK": "Truck",
    "MOTORCYCLE": "Motorcycle",
    "BUS": "Bus",
    "TRAILER": "Trailer",
    "LOW SPEED VEHICLE (LSV)": "Low Speed Vehicle",
    "INCOMPLETE VEHICLE": "Incomplete Vehicle",
    "OFF ROAD VEHICLE": "Off-Road Vehicle",
}

FUEL_MAP = {
    "GS": "Gas",
    "HE": "Hybrid",
    "DS": "Diesel",
    "CN": "CNG/LPG",
    "BF": "Bifuel",
    "EV": "Electric",
    "EL": "Electric",
}

DRIVE_MAP = {
    "FWD": "FWD",
    "RWD": "RWD",
    "AWD": "AWD",
    "4WD": "4WD",
}

# Clean up common ODI make aliases so the Make dropdown stays tidy.
MAKE_ALIASES = {
    "MERCEDES BENZ": "MERCEDES-BENZ",
    "MERCEDES-BENZ": "MERCEDES-BENZ",
    "VW": "VOLKSWAGEN",
    "CHEVY": "CHEVROLET",
    "LANDROVER": "LAND ROVER",
    "ROLLS ROYCE": "ROLLS-ROYCE",
    "ALFA-ROMEO": "ALFA ROMEO",
    "ASTON-MARTIN": "ASTON MARTIN",
    "HARLEY DAVIDSON": "HARLEY-DAVIDSON",
}


def log(msg: str) -> None:
    print(f"[{time.strftime('%H:%M:%S')}] {msg}", flush=True)


def pg_unescape(val: str) -> str:
    if val == r"\N":
        return ""
    if "\\" not in val:
        return val
    return (
        val.replace(r"\t", "\t")
        .replace(r"\n", " ")
        .replace(r"\r", "")
        .replace(r"\\", "\\")
    )


def normalize_country(raw: str) -> str:
    s = raw.strip()
    if not s:
        return ""
    up = s.upper()
    if up in ("UNITED STATES (USA)", "USA", "UNITED STATES"):
        return "United States (USA)"
    if up == "SOUTH KOREA":
        return "South Korea"
    if up == "UNITED KINGDOM (UK)":
        return "United Kingdom (UK)"
    return " ".join(w.capitalize() if len(w) > 2 else w.upper() for w in s.split())


def normalize_vtype(raw: str) -> str:
    s = raw.strip()
    if not s:
        return ""
    return VTYPE_MAP.get(s.upper(), s)


def parse_vpic_plain_zip(zip_path: str) -> tuple[dict[str, dict], dict]:
    """Stream selected tables from vPICList_lite_*.plain.zip without PostgreSQL."""
    t0 = time.time()
    wanted = {
        "vpic.country",
        "vpic.make",
        "vpic.manufacturer",
        "vpic.vehicletype",
        "vpic.wmi",
        "vpic.wmi_make",
    }
    countries: dict[int, str] = {}
    makes: dict[int, str] = {}
    manufacturers: dict[int, str] = {}
    vtypes: dict[int, str] = {}
    wmi_rows: list[tuple[int, str, int, int, int, int]] = []
    wmi_makes: dict[int, list[int]] = defaultdict(list)

    with zipfile.ZipFile(zip_path, "r") as zf:
        sql_names = [n for n in zf.namelist() if n.lower().endswith(".sql")]
        if not sql_names:
            sys.exit(f"no .sql file inside {zip_path}")
        member = sql_names[0]
        log(f"streaming vPIC dump: {member}")
        with zf.open(member, "r") as raw_f:
            txt = io.TextIOWrapper(raw_f, encoding="utf-8", errors="replace")
            cur_table: str | None = None
            for line in txt:
                if cur_table is None:
                    if line.startswith("COPY vpic."):
                        parts = line.split(None, 2)
                        tbl = parts[1].strip('"')
                        if tbl in wanted:
                            cur_table = tbl
                    continue
                if line == "\\.\n" or line == "\\.\r\n" or line.strip() == "\\.":
                    cur_table = None
                    continue
                cols = line.rstrip("\r\n").split("\t")
                if cur_table == "vpic.country" and len(cols) >= 2:
                    countries[int(cols[0])] = normalize_country(pg_unescape(cols[1]))
                elif cur_table == "vpic.make" and len(cols) >= 2:
                    makes[int(cols[0])] = pg_unescape(cols[1]).strip()
                elif cur_table == "vpic.manufacturer" and len(cols) >= 2:
                    manufacturers[int(cols[0])] = pg_unescape(cols[1]).strip()
                elif cur_table == "vpic.vehicletype" and len(cols) >= 2:
                    vtypes[int(cols[0])] = normalize_vtype(pg_unescape(cols[1]))
                elif cur_table == "vpic.wmi" and len(cols) >= 8:
                    wmi_id = int(cols[0])
                    wmi_code = pg_unescape(cols[1]).strip().upper()
                    mfr_id = int(cols[2]) if cols[2] != r"\N" and cols[2] else 0
                    make_id = int(cols[3]) if cols[3] != r"\N" and cols[3] else 0
                    vt_id = int(cols[4]) if cols[4] != r"\N" and cols[4] else 0
                    country_id = int(cols[7]) if cols[7] != r"\N" and cols[7] else 0
                    if wmi_code and len(wmi_code) in (3, 6):
                        wmi_rows.append((wmi_id, wmi_code, mfr_id, make_id, vt_id, country_id))
                elif cur_table == "vpic.wmi_make" and len(cols) >= 2:
                    wmi_makes[int(cols[0])].append(int(cols[1]))

    wmi_dict: dict[str, dict] = {}
    for wmi_id, wmi_code, mfr_id, make_id, vt_id, country_id in wmi_rows:
        mfr_name = manufacturers.get(mfr_id, "")
        make_name = makes.get(make_id, "")
        if not make_name and wmi_id in wmi_makes:
            linked = [makes.get(mid, "") for mid in wmi_makes[wmi_id] if makes.get(mid, "")]
            if linked:
                make_name = linked[0]
        vt_name = vtypes.get(vt_id, "")
        country_name = countries.get(country_id, "")
        prev = wmi_dict.get(wmi_code)
        # Prefer entries with richer metadata (vehicle type + manufacturer + country).
        score = int(bool(mfr_name)) + int(bool(vt_name)) + int(bool(country_name)) + int(bool(make_name))
        if prev is None or score > prev["_score"]:
            wmi_dict[wmi_code] = {
                "wmi": wmi_code,
                "manufacturer": mfr_name,
                "make": make_name,
                "vehicle_type": vt_name,
                "country": country_name,
                "_score": score,
            }

    stats = {
        "member": member,
        "countries": len(countries),
        "makes": len(makes),
        "manufacturers": len(manufacturers),
        "vehicle_types": len(vtypes),
        "raw_wmi_rows": len(wmi_rows),
        "unique_wmis": len(wmi_dict),
        "seconds": round(time.time() - t0, 1),
    }
    log(
        f"vPIC loaded in {stats['seconds']}s: "
        f"unique_wmis={stats['unique_wmis']:,}, mfrs={stats['manufacturers']:,}, makes={stats['makes']:,}"
    )
    return wmi_dict, stats


def parse_odi_complaints(
    zip_path: str, min_year: int, max_year: int
) -> tuple[dict[tuple[str, str, str], dict], dict]:
    """Stream FLAT_CMPL.zip and aggregate valid 11-char VIN prefixes."""
    t0 = time.time()
    counters = Counter()
    # key = (prefix8, year_char, plant_char)
    agg: dict[tuple[str, str, str], dict] = {}

    with zipfile.ZipFile(zip_path, "r") as zf:
        txt_names = [n for n in zf.namelist() if n.lower().endswith(".txt")]
        if not txt_names:
            sys.exit(f"no .txt file inside {zip_path}")
        member = txt_names[0]
        log(f"streaming ODI complaints: {member} (years {min_year}..{max_year})")
        with zf.open(member, "r") as raw_f:
            for raw_line in raw_f:
                counters["total_rows"] += 1
                line = raw_line.decode("latin-1").rstrip("\r\n")
                cols = line.split("\t")
                if len(cols) < 46:
                    counters["short_cols"] += 1
                    continue

                if cols[45].strip().upper() != "V":
                    counters["non_vehicle"] += 1
                    continue

                year_s = cols[5].strip()
                if not (len(year_s) == 4 and year_s.isdigit()):
                    counters["bad_year"] += 1
                    continue
                year = int(year_s)
                if year < min_year or year > max_year:
                    counters["out_of_year_range"] += 1
                    continue

                vin11 = cols[14].strip().upper()
                if not vin11:
                    counters["empty_vin"] += 1
                    continue
                if not VALID_VIN_RE.match(vin11):
                    counters["invalid_vin_chars"] += 1
                    continue

                expected_yc = YEAR_TO_CHAR.get(year)
                if not expected_yc or vin11[9] != expected_yc:
                    counters["year_code_mismatch"] += 1
                    continue

                # 49 CFR 565.15(d)(1): pos 7 is letter for 2010..2039, digit for 1980..2009.
                pos7 = vin11[6]
                if year >= 2010 and not pos7.isalpha():
                    counters["pos7_rule_mismatch"] += 1
                    continue
                if year <= 2009 and not pos7.isdigit():
                    counters["pos7_rule_mismatch"] += 1
                    continue

                make = re.sub(r"\s+", " ", cols[3].strip().upper())
                model = re.sub(r"\s+", " ", cols[4].strip().upper())
                if not make or not model or make in ("UNKNOWN", "N/A", "NONE") or model in ("UNKNOWN", "N/A", "NONE"):
                    counters["missing_make_model"] += 1
                    continue
                make = MAKE_ALIASES.get(make, make)

                mfr = re.sub(r"\s+", " ", cols[2].strip())
                drive = DRIVE_MAP.get(cols[27].strip().upper(), "") if len(cols) > 27 else ""
                fuel = FUEL_MAP.get(cols[29].strip().upper(), "") if len(cols) > 29 else ""

                key = (vin11[:8], vin11[9], vin11[10])
                rec = agg.get(key)
                if rec is None:
                    rec = {
                        "year": year,
                        "count": 0,
                        "make_model": Counter(),
                        "mfr": Counter(),
                        "drive": Counter(),
                        "fuel": Counter(),
                    }
                    agg[key] = rec
                rec["count"] += 1
                rec["make_model"][(make, model)] += 1
                if mfr:
                    rec["mfr"][mfr] += 1
                if drive:
                    rec["drive"][drive] += 1
                if fuel:
                    rec["fuel"][fuel] += 1
                counters["accepted_rows"] += 1

    stats = {
        "member": member,
        "seconds": round(time.time() - t0, 1),
        "unique_templates_raw": len(agg),
        **dict(counters),
    }
    log(
        f"ODI parsed in {stats['seconds']}s: total={counters['total_rows']:,}, "
        f"accepted={counters['accepted_rows']:,}, unique_templates={len(agg):,}"
    )
    return agg, stats


def build(args) -> None:
    t0 = time.time()
    out_path = os.path.abspath(args.out)
    tmp_path = out_path + ".tmp"
    report_path = os.path.join(os.path.dirname(out_path), "vin_quality_report.json")
    os.makedirs(os.path.dirname(out_path), exist_ok=True)
    if os.path.exists(tmp_path):
        os.remove(tmp_path)

    for p in (args.cmpl, args.vpic):
        if not os.path.exists(p):
            sys.exit(f"input archive not found: {p}")

    wmi_dict, vpic_stats = parse_vpic_plain_zip(args.vpic)
    agg, odi_stats = parse_odi_complaints(args.cmpl, args.min_year, args.max_year)

    # Resolve majority-voted metadata per template and filter by min_samples.
    rows: list[tuple] = []
    dropped_low_samples = 0
    dropped_unknown_wmi = 0
    for (prefix8, year_char, plant_char), rec in agg.items():
        if rec["count"] < args.min_samples:
            dropped_low_samples += 1
            continue
        wmi = prefix8[:3]
        wmi_info = wmi_dict.get(wmi)
        if args.require_vpic_wmi and wmi_info is None:
            dropped_unknown_wmi += 1
            continue
        (make, model), _ = rec["make_model"].most_common(1)[0]
        mfr_name = (wmi_info["manufacturer"] if wmi_info and wmi_info["manufacturer"] else "")
        if not mfr_name and rec["mfr"]:
            mfr_name = rec["mfr"].most_common(1)[0][0]
        vehicle_type = wmi_info["vehicle_type"] if wmi_info else ""
        country = wmi_info["country"] if wmi_info else ""
        fuel_type = rec["fuel"].most_common(1)[0][0] if rec["fuel"] else ""
        drive_train = rec["drive"].most_common(1)[0][0] if rec["drive"] else ""

        # Infer Electric for EV-only makes when ODI fuel_type is blank.
        if not fuel_type and make in ("TESLA", "RIVIAN", "LUCID", "POLESTAR", "FISKER", "VINFAST"):
            fuel_type = "Electric"

        rows.append((
            prefix8,
            year_char,
            plant_char,
            wmi,
            make,
            model,
            rec["year"],
            vehicle_type,
            country,
            mfr_name,
            fuel_type,
            drive_train,
            rec["count"],
        ))

    # Drop ultra-rare makes with < min_make_templates to keep Make dropdown clean.
    make_counts = Counter(r[4] for r in rows)
    if args.min_make_templates > 1:
        before = len(rows)
        rows = [r for r in rows if make_counts[r[4]] >= args.min_make_templates]
        dropped_rare_makes = before - len(rows)
    else:
        dropped_rare_makes = 0

    # Sort by (make, model, model_year, prefix8, year_char, plant_char) so per-make IDs are contiguous.
    rows.sort(key=lambda r: (r[4], r[5], r[6], r[0], r[1], r[2]))
    log(
        f"kept {len(rows):,} templates (dropped_low_samples={dropped_low_samples:,}, "
        f"dropped_unknown_wmi={dropped_unknown_wmi:,}, dropped_rare_makes={dropped_rare_makes:,})"
    )

    out = sqlite3.connect(tmp_path)
    out.execute("PRAGMA journal_mode=OFF")
    out.execute("PRAGMA synchronous=OFF")
    out.execute("PRAGMA cache_size=-131072")

    out.execute(
        """
        CREATE TABLE vin_prefixes (
            id           INTEGER PRIMARY KEY,
            prefix8      TEXT NOT NULL,
            year_char    TEXT NOT NULL,
            plant_char   TEXT NOT NULL,
            wmi          TEXT NOT NULL,
            make         TEXT NOT NULL,
            model        TEXT NOT NULL,
            model_year   INTEGER NOT NULL,
            vehicle_type TEXT NOT NULL DEFAULT '',
            country      TEXT NOT NULL DEFAULT '',
            mfr_name     TEXT NOT NULL DEFAULT '',
            fuel_type    TEXT NOT NULL DEFAULT '',
            drive_train  TEXT NOT NULL DEFAULT '',
            sample_count INTEGER NOT NULL DEFAULT 1
        )
        """
    )
    out.executemany(
        """
        INSERT INTO vin_prefixes (
            id, prefix8, year_char, plant_char, wmi, make, model, model_year,
            vehicle_type, country, mfr_name, fuel_type, drive_train, sample_count
        ) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
        """,
        [(i, *r) for i, r in enumerate(rows, start=1)],
    )

    out.execute(
        """
        CREATE TABLE wmi_codes (
            wmi          TEXT PRIMARY KEY,
            manufacturer TEXT NOT NULL,
            make         TEXT NOT NULL DEFAULT '',
            vehicle_type TEXT NOT NULL DEFAULT '',
            country      TEXT NOT NULL DEFAULT ''
        ) WITHOUT ROWID
        """
    )
    out.executemany(
        "INSERT INTO wmi_codes(wmi, manufacturer, make, vehicle_type, country) VALUES (?,?,?,?,?)",
        [
            (w["wmi"], w["manufacturer"], w["make"], w["vehicle_type"], w["country"])
            for w in sorted(wmi_dict.values(), key=lambda x: x["wmi"])
        ],
    )

    out.execute(
        """
        CREATE TABLE make_stats (
            make   TEXT PRIMARY KEY,
            count  INTEGER NOT NULL,
            min_id INTEGER NOT NULL,
            max_id INTEGER NOT NULL
        ) WITHOUT ROWID
        """
    )
    out.execute(
        """
        INSERT INTO make_stats(make, count, min_id, max_id)
        SELECT make, COUNT(*), MIN(id), MAX(id) FROM vin_prefixes GROUP BY make
        """
    )
    bad_ranges = out.execute(
        "SELECT make, count, min_id, max_id FROM make_stats WHERE max_id - min_id + 1 != count"
    ).fetchall()
    if bad_ranges:
        sys.exit(f"non-contiguous make id ranges: {bad_ranges[:5]}")

    log("creating indexes and metadata...")
    out.execute("CREATE INDEX idx_vin_make_model_year ON vin_prefixes(make, model, model_year)")
    out.execute("CREATE INDEX idx_vin_year_type ON vin_prefixes(model_year, vehicle_type)")
    out.execute("CREATE INDEX idx_vin_decode_exact ON vin_prefixes(prefix8, year_char, plant_char)")

    built_at = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    db_version = f"{built_at}-{len(rows)}"
    meta = {
        "schema_version": "1",
        "db_version": db_version,
        "built_at": built_at,
        "vin_prefixes": str(len(rows)),
        "wmi_codes": str(len(wmi_dict)),
        "makes": str(out.execute("SELECT COUNT(*) FROM make_stats").fetchone()[0]),
        "min_year": str(args.min_year),
        "max_year": str(args.max_year),
        "min_samples": str(args.min_samples),
        "vpic_source": vpic_stats["member"],
        "odi_source": odi_stats["member"],
    }
    out.execute("CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL) WITHOUT ROWID")
    out.executemany("INSERT INTO meta(key, value) VALUES (?,?)", meta.items())
    out.commit()

    log("running VACUUM + ANALYZE + integrity_check...")
    out.execute("VACUUM")
    out.execute("ANALYZE")
    integrity = out.execute("PRAGMA integrity_check").fetchone()[0]

    top_makes = out.execute(
        "SELECT make, count FROM make_stats ORDER BY count DESC LIMIT 25"
    ).fetchall()
    by_year = out.execute(
        "SELECT model_year, COUNT(*) FROM vin_prefixes GROUP BY model_year ORDER BY model_year"
    ).fetchall()
    by_vtype = out.execute(
        "SELECT vehicle_type, COUNT(*) FROM vin_prefixes GROUP BY vehicle_type ORDER BY COUNT(*) DESC"
    ).fetchall()
    distinct_models = out.execute(
        "SELECT COUNT(DISTINCT make || '|' || model) FROM vin_prefixes"
    ).fetchone()[0]

    out.close()
    os.replace(tmp_path, out_path)
    size_mb = os.path.getsize(out_path) / 1e6

    report = {
        "built_at": built_at,
        "db_version": db_version,
        "params": {
            "min_year": args.min_year,
            "max_year": args.max_year,
            "min_samples": args.min_samples,
            "min_make_templates": args.min_make_templates,
            "require_vpic_wmi": args.require_vpic_wmi,
        },
        "sources": {
            "vpic": vpic_stats,
            "odi": odi_stats,
        },
        "filtering": {
            "dropped_low_samples": dropped_low_samples,
            "dropped_unknown_wmi": dropped_unknown_wmi,
            "dropped_rare_makes": dropped_rare_makes,
        },
        "summary": {
            "templates": len(rows),
            "distinct_makes": len(set(r[4] for r in rows)),
            "distinct_models": distinct_models,
            "wmi_codes": len(wmi_dict),
            "integrity_check": integrity,
            "top_makes": {m: c for m, c in top_makes},
            "by_year": {str(y): c for y, c in by_year},
            "by_vehicle_type": {t or "(unknown)": c for t, c in by_vtype},
        },
        "output": {
            "path": out_path,
            "size_mb": round(size_mb, 2),
            "build_seconds": round(time.time() - t0, 1),
        },
    }
    with open(report_path, "w", encoding="utf-8") as fh:
        json.dump(report, fh, indent=2, ensure_ascii=False)

    log(f"done: {out_path} ({size_mb:.2f} MB) in {time.time() - t0:.1f}s; report -> {report_path}")
    log(
        f"templates={len(rows):,}, makes={report['summary']['distinct_makes']}, "
        f"models={distinct_models:,}, wmis={len(wmi_dict):,}, integrity={integrity}"
    )
    log("top 12 makes: " + ", ".join(f"{m}:{c:,}" for m, c in top_makes[:12]))


def main() -> None:
    ap = argparse.ArgumentParser(description="Build read-only mockvin.sqlite from NHTSA ODI + vPIC")
    ap.add_argument("--cmpl", default="data/nhtsa_raw/FLAT_CMPL.zip", help="path to NHTSA FLAT_CMPL.zip")
    ap.add_argument(
        "--vpic",
        default="data/nhtsa_raw/vPICList_lite_2026_12.plain.zip",
        help="path to NHTSA vPICList_lite_*.plain.zip",
    )
    ap.add_argument("--out", default="data/mockvin.sqlite", help="output SQLite path")
    ap.add_argument("--min-year", type=int, default=2001, help="minimum model year (inclusive)")
    ap.add_argument("--max-year", type=int, default=2027, help="maximum model year (inclusive)")
    ap.add_argument(
        "--min-samples",
        type=int,
        default=2,
        help="minimum ODI observations per (prefix8, year, plant) template",
    )
    ap.add_argument(
        "--min-make-templates",
        type=int,
        default=5,
        help="minimum templates required for a make to be included",
    )
    ap.add_argument(
        "--require-vpic-wmi",
        action="store_true",
        default=True,
        help="require WMI to exist in official vPIC WMI table (default true)",
    )
    ap.add_argument(
        "--no-require-vpic-wmi",
        dest="require_vpic_wmi",
        action="store_false",
        help="allow WMIs missing from vPIC",
    )
    args = ap.parse_args()
    build(args)


if __name__ == "__main__":
    main()

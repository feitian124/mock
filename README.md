# USA address

## source 1 - Netsyms Technologies

https://www.reddit.com/r/selfhosted/comments/16hfsf8/i_built_a_database_of_us_street_addresses_for/

Address Database 2023
Self-hosted address autocomplete suggestions

A SQLite database file with over 130 million U.S. address records. Indexed for very fast queries, even on slow hardware. Sourced from government datasets and cleaned up with a variety of tools.

Columns
id INTEGER
zipcode CHAR(5)
number VARCHAR(30)
street VARCHAR(200)
street2 VARCHAR(40)
city VARCHAR(50)
state CHAR(2)

Download
File is approx. 14 GB uncompressed (4 GB zipped). Click here for a small sample to test with if you’re not sure about grabbing all that data.

Processing and hosting all that data costs money and time. Pay what you think is fair, or pay nothing if you want. It’s up to you.
 
SHA256: 89152798543ebdd5fadf8a6a4cc47d835985e96531260fb3872581f9e4796580 addressdb_autocomplete.sqlite.zip

Need Latitude and Longitude?
There is also a version of the database with latitude and longitude columns for every address.

You can choose which file to download (or get both) after purchasing above.

SHA256: eafe385373e8fbc812e233d045af6c1df61b323c3f19070da63d8bf70948bebc addressdb_geo.sqlite.zip

Sources
Data is from the National Address Database version 14 for all states with complete coverage. The remainder is from the OpenAddresses project, which collects and standardizes various government address datasets. Data was processed and sanitized with several scripts. Problematic addresses were cleaned up with the U.S. Census geocoder.

## source 2

https://github.com/millbj92/US-Zip-Codes-JSON

7.0M USCities.json

# US-Zip-Codes-JSON
List of all US Zip codes in JSON format. Includes Latitude, Longitude, City, State, County, and of course, Zip Code.

Feel free to fork and use in your own project :)

## Bugs / extending / general QOL updates

As stated above, you're definitely more than welcome to fork and keep a copy on your own GH, all I ask is if you do find a bug, please let me know as it seems this repo tens to be the one people find first.
I would also love to extend this at some point to include possibly some more general info about the location and/or possibly new JSON files for different countries. 
If you think of any cool ideas on how to extend this please make a comment in the discussions or submit a PR for the feature. There are a ton of ways extending this could further help people and 

## Extending

If you'd like to extend the data structure a bit to include some more helpful info, please just try and keep the general data structure the same. I.E. Don't add one or two properties to just YOUR specific area code and call it a day.
You can, however, create the props for every object and give values to only your zip code. 

Generally, I just want to make sure that if someone were to load this into an API, etc, that the client can always expect the same general structure.


Thanks for reading. 

---

# Mock US address service

This repository also contains a small self-hosted mock US address service built from the data above, meant for test-data generation (e.g. Guidewire PolicyCenter testing) on a 2 GB RAM VPS.

- `scripts/build_db.py` — samples the full database into a compact read-only SQLite file: 50 states + DC, ~2M real addresses, every source ZIP covered, plus ZIP metadata (county, latitude, longitude) from `USCities.json`.
- `cmd/server`, `internal`, `web` — single Go binary (no CGO): read-only SQLite, JSON API, embedded web UI, per-IP rate limiting.
- `deploy/` — systemd unit and nginx example.
- `docs/DEPLOY.md` — build, deploy and API reference.

Quick start:

```bash
python scripts/build_db.py --source /data/addressdb/addressdb_autocomplete.sqlite --zips USCities.json --out data/mockaddress.sqlite
go run ./cmd/server -db data/mockaddress.sqlite -addr 127.0.0.1:8080
# open http://127.0.0.1:8080/
```
# Barcode Print and Apply Controller

Prints the right label for each unit on a packing line. It chooses the label for the product and the customer, gives every unit its own SSCC or serial number, sends the label to the printer, and compares what the reader sees on the unit with what was printed. When they differ, the station stops.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by unit tests and an automated run
through its pages, forms and API with test data. Printing was checked against the practice printer inside the
application only, not against a real label printer, applicator or barcode verifier. It has not been used in production.

## Features

- Stations with a network printer (raw TCP, usually port 9100). Paper, ribbon, head, pause and buffer are read with `~HS` before each label.
- A second mode returns the ZPL to the machine through the API, for printers that the controller cannot reach.
- Label templates in ZPL with fields such as `{lot}` and `{gs1:01,17,10}`. The application builds the GS1-128 data: check digits, FNC1 separators and Code 128 subsets.
- Preview of each label in the browser, with warnings about narrow bars, low bars and missing quiet zones.
- Template versions with approval by a second person. Commands that would change the printer or print several copies are refused.
- Rules that choose the template by product and customer, customer, product, or for everything else.
- Runs with lot, dates and quantity. The line starts only after somebody scanned a correct first label.
- A repeated request for the same unit prints nothing, so a machine can safely ask again.
- Reading back by a fixed reader: right, unreadable, print grade too low, wrong label, duplicate, or missing.
- Automatic stop after several unreadable labels, at once after a wrong or duplicate label, when the printer fails, and when the reader is silent.
- Replacement labels with new numbers. The old label is made void and stays in the records.
- A run closes only when every printed label is accounted for.
- Report of read rate, wasted labels, and stop time by reason, with CSV export.
- Practice printer inside the application, with simulated disturbances, to try a line before the hardware is there.
- Product import from CSV.

## Rules and formulas

- **Template choice:** the most specific rule wins: product and customer, customer, product, everything else. The run keeps the approved version it was loaded with, and a copy of the product data.
- **SSCC** = extension digit + GS1 company prefix + serial reference filled up to 17 digits + check digit. A number is used up as soon as a label is requested, even if printing fails.
- **Check digit:** weights 3 and 1 from the right, modulo 10.
- **Reading order:** a scan is compared with the oldest label that is not read yet. If a later label is seen, the ones before it become missing. A rejected or missing unit that is put back on the line is accepted when its own label is read.
- **Labels used of the quantity** = good + not read yet + rejected. Missing, failed and void labels free their place.
- **Read rate** = labels the fixed reader accepted at once ÷ labels it judged.
- **Wasted** = (void labels for units + first labels) ÷ labels printed.
- After a wrong or duplicate label, only a labelling lead can restart the station.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later and nothing else.

    go run .

Open http://127.0.0.1:8040 and enter the setup code printed in the terminal.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8040` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

## First steps

1. Enter your GS1 company prefix in the settings. If another system uses the same prefix, choose a different extension digit or start above its last number.
2. Turn on the practice printer (for example port 9101) and add a station with the address `127.0.0.1` and that port.
3. Add products. The GTIN must be the one of the labelled unit, not of the piece inside.
4. Make a template. The form starts with a working 4 × 3 inch label for 203 dpi. Let somebody else approve it.
5. Add a rule, plan a run, load it, print and scan the first label.
6. Change the station to the real printer, and repeat the first label there before you use it on goods.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Stations | `/stations` | Viewer |
| Runs | `/runs` | Viewer |
| Labels | `/labels` | Viewer |
| Products | `/products` | Viewer |
| Templates and rules | `/templates` | Viewer |
| Reports | `/reports` | Viewer |
| Practice printer | `/practice` | Viewer |
| Settings | `/settings` | Labelling lead |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
|---|---|
| Viewer | see everything, export |
| Line operator | plan, load and close runs, release the first label, print, scan, settle labels, restart after ordinary stops |
| Labelling lead | also stations, products, templates and approval, rules, settings, restart after a wrong or duplicate label, take back accepted labels |
| Administrator | also users, API tokens, audit trail, backup |

## API

The line controller calls `print` when a unit arrives and passes on what the reader reports to `scan`. Create a token with the role of the line operator.

    TOKEN=...
    BASE=http://127.0.0.1:8040/api/v1

    # a unit has arrived; "unit" makes the request safe to repeat
    curl -X POST $BASE/stations/PACK-1/print -H "Authorization: Bearer $TOKEN" -d '{"unit":"C-000871"}'

    # result of the reader; empty data means it could not read; grade is optional
    curl -X POST $BASE/stations/PACK-1/scan -H "Authorization: Bearer $TOKEN" \
      -d '{"data":"]C100076104250000000030","grade":"B"}'

    # may the line print, and why not
    curl $BASE/stations/PACK-1 -H "Authorization: Bearer $TOKEN"

    curl -X POST $BASE/stations/PACK-1/stop -H "Authorization: Bearer $TOKEN" -d '{"reason":"Guard open"}'

    # hand over a run from the planning system
    curl -X POST $BASE/runs -H "Authorization: Bearer $TOKEN" \
      -d '{"number":"4711","station":"PACK-1","product":"JAM-12","customer":"Superkauf","lot":"L24A07","produced":"2026-12-22","quantity":480}'

    curl "$BASE/labels?q=076104250000000030" -H "Authorization: Bearer $TOKEN"

`scan` answers 200 with `result` (`pass`, `no_read`, `wrong_label` or `duplicate`), `reject` and `stopped`. Scans may hold a
symbology prefix such as `]C1` and must send FNC1 as the control character GS (`\u001d` in JSON). `print` answers 201 for a new
label, 200 for a repeated unit, and 422 with `{"error":"..."}` when nothing may be printed.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| GET | `/api/v1/stations/{code}` | Viewer |
| POST | `/api/v1/stations/{code}/print` | Line operator |
| POST | `/api/v1/stations/{code}/scan` | Line operator |
| POST | `/api/v1/stations/{code}/stop` | Line operator |
| POST | `/api/v1/runs` | Line operator |
| GET | `/api/v1/runs/{number}` | Viewer |
| GET | `/api/v1/labels` | Viewer |
<!-- /endpoints -->

## Limits

- Not tested with a real printer. Fonts, print speed and darkness depend on the printer, and the preview is only a drawing. The preview shows Code 128, text and boxes; other symbols appear as a frame, and only Code 128 fields are filled with GS1 data.
- Only ZPL II is supported, not EPL, TSPL, IPL or printer drivers. Text direction other than upright is not shown correctly.
- A raw TCP connection does not confirm that a label came out. The reader is that proof; on a station without a reader, labels count as good when they were sent.
- The application does not control the applicator, the conveyor or the reject gate. A line controller has to act on the answers. It is not a safety function.
- The reader must send one result for each unit. A second result for the same unit is treated as a duplicate label.
- A barcode grade is only passed on from a verifier. The application does not grade barcodes, and its warnings do not show that a label meets the GS1 General Specifications or a customer rule. The limits are settings: check them against the current specification.
- A company prefix must be yours. The application cannot check that.
- All labels are held in memory. Each print and scan looks through them, which suits some hundreds of thousands of labels; use a new data folder after that.
- There is no page to delete old labels, no email and no ERP connection other than the API.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->

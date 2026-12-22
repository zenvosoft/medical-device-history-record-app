# Medical Device History Record App

Builds the full production record of each medical device or lot: the steps with their signatures, test values, component lots, equipment, nonconformances, label, and the release. The complete record is one printable page.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run through its pages, forms and API with test data, plus unit tests of the step rules, identifiers and statistics. No label scanner and no test device was connected: scans were entered as text. It has not been used in production and not been validated: try it with your own data first.

## Features

- **Master revisions** with steps, limits and components. A second person approves them, and they do not change afterwards.
- **One record for each serial number**, or one for a whole lot.
- **Guided work:** the page shows the next step with its instruction. A step cannot be signed before the ones in front of it are finished and its components are recorded.
- **Four kinds of step:** work, passed or failed, measurement within limits, and label check by scan.
- **Second person** for the steps that need it, and steps that are done once for all devices, such as sterilisation.
- **Component lots** with inspection, expiry and stock. Only accepted lots can be built in. Parts can have their own serial number.
- **Equipment** with calibration dates. Overdue equipment cannot be used, and a list shows every result made with it.
- **Nonconformances:** a failed step stops the device until quality decides on rework, scrap, use as it is, or a wrong entry.
- **Release** by a person who did not work on the order, only when nothing is missing.
- **Trace** from a component lot, part, tool or customer to the devices, and back.
- **Shipments and returns.**
- **Reports** with yield, failures by step, mean, standard deviation and Cpk.
- **Files** such as certificates with checksums, CSV export and a JSON API for testers and purchasing systems.

## How it works

1. Production adds a device and writes revision 1 with its steps and components. Quality approves it.
2. Component lots are received, inspected and accepted.
3. Production starts a record with lot and quantity. The serial numbers are given at once.
4. People record components and sign steps on the page of each device.
5. Quality decides on nonconformances, reads the full record and releases it.
6. Shipments are recorded, so that a lot can be found at the customers later.

## Rules and formulas

- Step finished = passed or accepted by decision, and checked by a second person if the step asks for it. A value on the limit passes.
- A component is complete when the recorded quantity reaches the quantity for one device. For a lot, this is multiplied by the planned quantity.
- Stock of a component lot = received − built in − taken out and used up.
- Use by = day of production + months. If the month is shorter, it is the last day of that month.
- UDI text = (01) identifier (11) production (17) expiry (10) lot (21) serial number, in the GS1 form. The label step compares the scan with it. Brackets, the prefix of the scanner and control characters are ignored. Without an identifier, serial number or lot is compared.
- The record of a scrapped device ends with the decision. Later steps for the whole order are not shown in it.
- Rework: the signatures of the device from the chosen step on no longer count. They stay in the record.
- Nobody can check their own step, decide on a nonconformance they reported, approve a revision they worked on, or release an order they worked on.
- An entry can be taken back only while no later step is signed. It stays readable with the reason.
- A component lot that is rejected later stops the release of the devices that contain it.
- Name, identifier, label text and maker are kept in the record as they were at its start.
- After the release the record does not change. Its checksum is stored and compared each time the record is opened. Later remarks are kept apart.
- Yield = released ÷ planned × 100. Right the first time = devices without a nonconformance ÷ devices started × 100. Wrong entries are left out.
- Cpk = distance from the mean to the nearer limit ÷ (3 × standard deviation with n − 1).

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

Open http://127.0.0.1:8090 and enter the setup code printed in the terminal. Enter name and address of the maker under Settings, and create an account for each person who signs.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8090` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

**Backup:** the backup in the administration menu holds the records, but not the attached files. Save the folder `files` inside the data folder as well.

**Label text:** the text is free and can be changed for each device. What a label has to say depends on the market. Verify it in the rules that apply to you, for example 21 CFR Part 801 and Part 830 in the USA or Annex I and Annex VI of Regulation (EU) 2017/745, and the UDI format in the GS1 General Specifications.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Overview | `/dashboard` | Reader |
| Records | `/orders` | Reader |
| Nonconformances | `/ncs` | Reader |
| Trace | `/trace` | Reader |
| Shipments | `/shipments` | Reader |
| Component lots | `/lots` | Reader |
| Equipment | `/equipment` | Reader |
| Devices | `/devices` | Reader |
| Reports | `/reports` | Reader |
| Settings | `/settings` | Quality |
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
| Reader | see and print all records, trace, reports |
| Production | also devices and draft revisions, component lots, equipment, start records, sign steps, report nonconformances, ship |
| Quality | also approve revisions, accept lots, decide, release, reject, settings |
| Administrator | also users, API tokens, audit trail, backup |

## API

Create a token under API tokens. A reader token is enough to ask, a production token to send results.

    TOKEN=...
    BASE=http://127.0.0.1:8090/api/v1

    # state of an order and what is missing for the release
    curl "$BASE/records/DHR-00001" -H "Authorization: Bearer $TOKEN"

    # the record of one device
    curl "$BASE/devices/PX-00001" -H "Authorization: Bearer $TOKEN"

    # where is this component lot, and who received it?
    curl "$BASE/component-lots?part=PCB-7&lot=B100" -H "Authorization: Bearer $TOKEN"

    # result of a tester: value for a measurement, passed for a check, scan for a label
    curl -X POST "$BASE/records/DHR-00001/results" -H "Authorization: Bearer $TOKEN" \
      -d '{"serial":"PX-00001","step":30,"value":2.5,"equipment":"LT-1","note":"Tester 4"}'

    # a delivery; the same message sent twice is stored once
    curl -X POST "$BASE/component-lots" -H "Authorization: Bearer $TOKEN" \
      -d '{"part":"PCB-7","lot":"B102","supplier":"Board House","quantity":50}'

A result that does not pass needs a note and opens a nonconformance. A step can be recorded once, so a repeated message is refused with status 422.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| GET | `/api/v1/records/{number}` | Reader |
| GET | `/api/v1/devices/{serial}` | Reader |
| GET | `/api/v1/component-lots` | Reader |
| POST | `/api/v1/records/{number}/results` | Production |
| POST | `/api/v1/component-lots` | Production |
<!-- /endpoints -->

## Limits

- The software does not claim compliance with 21 CFR Part 820, Part 11, ISO 13485 or the EU rules for medical devices, and it is not validated. Your quality unit decides whether a password is enough as a signature.
- Barcodes are not drawn or printed. The page shows the text of the label and compares the scan. Only identifiers in the GS1 form with 14 digits are checked.
- An order is released or rejected as a whole. Scrap single devices before, or start smaller orders.
- At most 500 devices with serial numbers fit in one order.
- A shipped device that comes back is recorded as returned. Repair and a second shipment are not included.
- Complaints, corrective actions and reports to authorities are not included.
- A new calibration date does not judge older results. The list on the page of the equipment shows which ones to look at.
- No email. Open work is shown on the overview.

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

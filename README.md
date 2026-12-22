# Stability Study Tracker

Plans long-term product tests and reads the shelf life from the results. It knows which sample must leave which chamber this week, who still owes a result, which value does not fit the trend, and how many months the data support today.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run
through its pages, forms, CSV import and API with test data. The statistics are covered by unit tests with
values from printed tables and by examples calculated by hand. It has not been used in production and is not
a validated system: compare it with your own calculations before you rely on it.

## Features

- **Protocols** with tests, acceptance limits, climates, pull months, pull window and time for testing. A second person approves them. Changes need a new version.
- **Studies** per batch. The number of samples is checked against the plan before the start.
- **Schedule** of all pulls with window, chamber and shelf, workload for the next 12 months, CSV export and labels to print.
- **Sample count** per condition, with extra withdrawals, transfers between chambers and a warning when the rest does not cover the plan.
- **Results** with single measurements, mean and standard deviation, results below a reporting limit, and pass or fail tests.
- **Second-person review.** Results outside the limits need the outcome of an investigation first. A laboratory error voids the value but keeps it on record.
- **Flag for unusual values** that are inside the limits but do not follow the trend of the batch.
- **Trend charts** with the fitted line, its 95% confidence limit and the acceptance limits.
- **Shelf life estimate** over all batches, with a test whether batches may be combined.
- **Chambers** with readings from a logger, mean kinetic temperature, calibration date, and excursions that are found automatically and linked to the studies that were inside at that time.
- **Report** per study to print, and a report on late and missed pulls.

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

Open http://127.0.0.1:8065 and enter the setup code printed in the terminal.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8065` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

## Set up

1. Add two study managers under Users, because the author of a protocol cannot approve it.
2. Under Master data add products (one per pack), storage conditions with tolerances, and tests with their unit and decimals. Check the site rules.
3. Add the chambers and connect their data loggers to the API, or load logger files.
4. Write a protocol and let the second study manager approve it.
5. Add a study for a batch, choose chamber and number of units per condition, and start it. Studies that already run can be entered with their real start date and past pulls.

The rules for shelf life are settings. The starting values follow the approach of the ICH guideline Q1E (evaluation of stability data): batches are combined when p is above 0.25, and the shelf life is at most twice the period covered by long-term data and at most 12 months longer. Check the current text of the guideline that applies to your product and change the settings if needed.

## Rules and formulas

- Month 0 is one initial test for the whole study. Later pulls are due on the same day of the month as the start, or on the last day of a shorter month.
- A pull before its window is refused. A pull after it needs a reason, and so does a pull with fewer units than the tests need.
- The mean is rounded to the decimals of the test, then compared with the limits.
- A result can be corrected until it is reviewed. After that a study manager must reopen it.
- A deviation of a chamber becomes an excursion when it lasts for the grace time of the site rules. It ends with the first reading inside the tolerances.
- A study can be completed when every time point is done or skipped.

| Figure | Formula |
|---|---|
| Units needed | number of pulls × units of all tests |
| Units left | placed − pulled − taken out |
| Trend line | least squares, y = a + b·x |
| Confidence limit of the mean | a + b·x ± t · s · √(1/n + (x − x̄)² ÷ Sxx); 95% one-sided, or two-sided with two limits |
| Unusual value | outside a + b·x ± t · s · √(1 + 1/n + (x − x̄)² ÷ Sxx) of the earlier results, from the fourth time point |
| Comparison of batches | F test of the slopes, then of the start values |
| Supported shelf life | whole months of the smaller value: month where the confidence limit meets the acceptance limit, or longest period the data allow |
| Longest period | smaller of data × factor and data + extra months; only the data themselves without long-term storage or after a significant change at accelerated conditions |
| Months of data | last month with a reviewed result, of the batch with the least data |
| Mean kinetic temperature | 10,000 K ÷ −ln(mean of e^(−10,000 K ÷ T)), activation energy 83.144 kJ/mol |
| Pulled in the window | pulled inside the window ÷ (pulled + missed) |

A significant change is a result outside the limits, or a change from the start by the percentage that the protocol names for the test.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Schedule | `/schedule` | Viewer |
| Studies | `/studies` | Viewer |
| Shelf life | `/analysis` | Viewer |
| Results to review | `/review` | Analyst |
| Chambers | `/chambers` | Viewer |
| Protocols | `/protocols` | Viewer |
| Reports | `/reports` | Viewer |
| Master data | `/setup-data` | Study manager |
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
| Viewer | see everything, export, print |
| Analyst | record pulls, enter results, review results of others, take or move samples, add chamber readings |
| Study manager | protocols, studies, investigations, skipped time points, excursions, chambers, master data |
| Administrator | also users, API tokens, audit trail, backup |

## API

Create a token under API tokens.

    TOKEN=...
    BASE=http://127.0.0.1:8065/api/v1

    # readings from a data logger; without "at" the present time is used
    curl -X POST $BASE/readings -H "Authorization: Bearer $TOKEN" \
      -d '{"chamber":"CH-1","readings":[{"at":"2026-01-31T14:05:00Z","temp":25.1,"rh":60.2}]}'

    # which chambers are outside their limits or silent?
    curl $BASE/chambers -H "Authorization: Bearer $TOKEN"

    # pulls of the next 30 days, with everything that is overdue
    curl "$BASE/pulls?days=30" -H "Authorization: Bearer $TOKEN"

    # results from a laboratory system; leave out "condition" for the initial test
    curl -X POST $BASE/results -H "Authorization: Bearer $TOKEN" \
      -d '{"study":"ST-2026-001","condition":"25/60","month":3,"results":[{"test":"ASSAY","value":"99.5 99.7"},{"test":"IMP","value":"<0.05"}]}'

    # all results of a study
    curl $BASE/studies/1/results -H "Authorization: Bearer $TOKEN"

`study` takes the number or the ID. Values are text, so that `<0.05`, `pass` and several measurements are possible.
The pull must be recorded before its results. Refused requests return 422 with `{"error":"..."}`.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| POST | `/api/v1/readings` | Analyst |
| GET | `/api/v1/chambers` | Viewer |
| GET | `/api/v1/pulls` | Viewer |
| POST | `/api/v1/results` | Analyst |
| GET | `/api/v1/studies/{id}/results` | Viewer |
<!-- /endpoints -->

## Limits

- The estimate uses straight lines. Changes that are not linear, transformed data and results below a reporting limit are not modelled; the last are left out of the line.
- Batches are the only factor. Strengths, pack sizes, bracketing and matrixing are not analysed together. Use one product per pack.
- When accelerated storage shows a significant change, nothing is added beyond the data. Guidelines may allow more with intermediate data; that is a decision for an expert.
- The approval and the review are records in this program with the name of the signed-in user. They are not qualified electronic signatures, and no compliance with rules such as 21 CFR Part 11 is claimed.
- Chamber alarms are shown on the pages and in the API only. The program sends no messages and does not control chambers.
- Readings are stored as daily summaries and excursions. Keep the original logger files.
- Reports are web pages to print. Laboratory files cannot be attached.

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

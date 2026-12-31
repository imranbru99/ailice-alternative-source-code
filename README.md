# AIlice Alternative Source Code in Go: Research with Small Language Models You Can Check

**Headwater** is an open source, self-hosted AIlice alternative written in Go. It splits a question into a tree of small questions, reads your files and web pages, and leads every line of the answer back to the sentence it came from. It works with small local language models, or with none at all. Teams, billing, API, webhooks and administration are in the same program.

![Headwater first page: a question drawn as streams that flow into one answer](docs/screenshots/home.jpg)

## What it is for

An answer that sounds right is not yet an answer you can use. You have to know where it was read, whether another source says something else, and what nobody found out. Headwater keeps that way back open.

![A finished inquiry with its answer, findings and the tree of questions](docs/screenshots/inquiry.jpg)

The demo data is invented: the town, the ferry and all numbers.

## Features

### A tree you can work on

- Each branch has one question, a budget and an end
- Cut a branch off, even while its request is out. What it found no longer counts
- Ask a branch differently, add a question, or add a source while the rest goes on
- Take a branch over yourself. The inquiry waits for you there and works on everywhere else
- Questions that repeat or go in circles are not asked twice, and a tree cannot grow past its limits

![A branch with its two findings, their places and the tools to change it](docs/screenshots/branch.jpg)

### Every finding has a fixed form

- What is said, the exact words, their place, the doubt, and what is missing
- Words that do not stand in the source are refused, whoever wrote them: a rule, a model or a colleague
- Places are exact to the character, also with emoji, combined letters and right-to-left text
- One click opens the source at the marked sentence. Mark another one to add your own finding

![Source text with marked sentences and a form for an own finding](docs/screenshots/source.jpg)

### Contradictions stay visible

- Two sources with two numbers are put side by side
- A calculation that needs the disputed number waits
- A person decides and can write down why. Then the answers are written again

![Two findings that cannot both be right, side by side](docs/screenshots/contradictions.jpg)

### Sums with their steps

- Exact fractions, no rounding on the way, and units that have to fit together
- Formulas use figures of branches (`B2.1`) or findings (`F7`), with `sum`, `mean`, `min`, `max`, `round`, `share` and `change`
- If a finding falls, the sums that rest on it are done again

### Sources that are kept

- Web pages, PDF, Word (.docx), Excel (.xlsx), CSV, Markdown and text, up to 5 MB each
- Copies with date and SHA-256, in shared collections or for one inquiry only
- `robots.txt` is respected, and there is a pause between two pages of the same site
- With your own SearXNG service it can also search. Otherwise it reads the links you name and fitting pages on the same sites
- Deleting a source empties the findings, answers and model replies that rest on it. Before that you see what it takes along

### Reports and repeats

- Export as Markdown, HTML, CSV and JSON, with sources, check sums and open questions. Cells that look like formulas are made harmless
- Share a report by link without the names of colleagues, and end the link at any time
- Ask the same questions again by hand, weekly or monthly, and see what is new, changed or gone

| The report | What has changed |
| --- | --- |
| ![Report with answer, tree and exports](docs/screenshots/report.jpg) | ![Comparison of two editions of an inquiry](docs/screenshots/changes.jpg) |

### Made for small models

- Five small jobs: divide, search words, read, compare, sum up. Each request does one of them, with a short text
- An answer in the wrong form is asked for once more. Then a written rule does the job, and the report says so
- The bench gives several models the same tasks with known answers and shows right answers, form, time and price. Then you choose a model for each job

![Bench: right answers, form, tokens, time and cost for each job](docs/screenshots/bench.jpg)

### Limits that hold

- Levels, width, branches, passages, pages, tokens, minutes and money for each inquiry, and money for a month
- The highest possible price is set aside before a request is sent, also when several branches work at once
- After a crash or stop, a request with an unknown end counts as paid and is not sent again by itself
- A double click starts one inquiry, not two

### Text is only text

- Orders in pages, files or model answers cannot start branches, change limits or reach other workspaces
- No address is opened because a text says so. Private network addresses are blocked, also after a redirect
- The program does not run generated code

A model can still be fooled into a wrong statement by a hostile page. A genuine quotation proves that the source says it, not that it is true.

### And also

- **Outlines**: question trees with places to fill in, such as `{product}`
- **Private inquiries** that only one person sees. API keys never read them
- **Notices**: signed webhooks with numbers only, never with questions or findings, tried again after 1, 5 and 30 minutes

| Overview | On the phone | A source on the phone |
| --- | --- | --- |
| ![Overview](docs/screenshots/dashboard.jpg) | ![Inquiry on the phone](docs/screenshots/phone-inquiry.jpg) | ![Source on the phone](docs/screenshots/phone-source.jpg) |

## An outline looks like this

```
What is the price of {thing}?
What does {thing} cost in a year?
	What does the power for {thing} cost in a year?
	What does the insurance of {thing} cost in a year?
Five years in all = B1 + (B2.1 + B2.2) * 5
```

## API

```bash
curl -X POST http://127.0.0.1:8080/api/v1/inquiries \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"question": "How long does the battery last?", "collections": [1], "wait": 20}'
```

Or check a quotation:

```bash
curl -X POST http://127.0.0.1:8080/api/v1/sources/1/verify \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"quote": "The battery lasts about 12 years"}'
```

The documentation page of the running program explains every address, outlines, formulas and notices.

## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Search, filters and CSV export in every module |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything in the workspace, including plan and payments |
| Manager | Team, API keys, model connection, activity log, all modules |
| Editor | Create and change records, start work |
| Viewer | Read and export |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, or Docker.

```bash
git clone https://github.com/imranbru99/ailice-alternative-source-code.git
cd ailice-alternative-source-code
go run . -demo
```

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. Back up the `data` volume: it holds the database and the encryption key.

## Connecting a language model

Headwater works without a model. Written rules then divide questions, search by words, copy the best sentence and compare figures, and their work is marked. Rules understand no meaning: a question in other words than the source may stay without an answer, and sometimes a sentence is chosen that only shares its words.

For better reading connect any service with an OpenAI-compatible chat endpoint. Enter its prices under **Limits and costs**: costs and limits are calculated from these prices and the tokens the service reports. You can add more models under **Models** and give each job its own.

The connection was tested against stand-in servers, not against a real language model.

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go              start-up and shutdown
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/app         inquiries, sources, reports, bench, notices
internal/read        text and places from pages, PDF, Word, Excel, CSV
internal/quote       finds quotations in a source
internal/find        search by words
internal/num         figures, units and exact calculations
internal/form        requests to models, their forms, and the rules
internal/web         polite reading of web pages
internal/robots      robots.txt
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`.

## Known limits

- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- The Docker files are provided as a starting point and were not run in the release checks.
- It was tested on Linux with Chrome. macOS, Windows, other browsers and screen readers were not tried.
- The rules that divide questions are written for English. Search by words also works in other languages, but less well.
- PDF files that are scans, protected by a password or built in unusual ways are refused or may lose text. There is no text recognition for pictures.
- Pages that need JavaScript to show their text cannot be read.
- The search service was tested against a stand-in, not against a real SearXNG.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

## About the name

AIlice is an open source, autonomous general-purpose AI agent, developed since 2023 and listed under Myshell. It is built around open language models and splits work into a tree of agents that call each other, for research, coding and system tasks. Its authors describe this design in a paper (arXiv 2512.02605).

Headwater is an independent project written from scratch in Go. It covers research only: it does not write or run programs and does not manage systems. It contains no code, texts or images from AIlice and is not affiliated with or endorsed by its authors. The name belongs to its owners and is used here only to say what this project is an alternative to.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99

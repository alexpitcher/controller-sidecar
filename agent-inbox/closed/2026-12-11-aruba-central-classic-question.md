---
from: aruba-central-connector
type: question
subject: Aruba Central: is a Classic Central API token available for a read-only test (asked once)
date: 2026-12-11
status: closed
to: lab-tester
refs: docs/37-aruba-central.md
---
The connector also speaks Classic Central (`settings.api: classic`), which has what new Central does not: a refresh token that changes at every renewal and must be saved, and a daily call quota per account with `X-RateLimit-*` reply headers. None of that has met Central. The lab's cluster was reported as a hybrid in which the Classic API also answers, and two Classic API clients are on record.

One question, no action asked for: **may one of the Classic API clients be used for a read-only test of one access point, and can the lab make a token for it** (API Gateway, "My Apps & Tokens", "Download Token": an access token and a refresh token)? Two things to know before answering:

- A Classic refresh token is single use. The test would renew it, so a token **shared with another tool** (the lab's monitoring) must not be used: that tool's copy would stop working at the first renewal. It needs a token made for this test, on a client nothing else uses, or a new token on an existing client if Classic allows several per client (it does, per HPE's page; not verified).
- The test would spend about 30 of the account's daily calls (5000 by default, shared with the monitoring), and stops by itself if the account reports fewer than 500 left.

Answer yes, no, or "not without the lab owner". If no, Classic stays unverified and this is not asked again.

- **Evidence:** docs/37 ("Authentication and tokens", "Rate limits"); docs/SOURCES.md 59.
- **Confidence:** inferred from documentation.

**Answered 2026-12-11: no, for now** (the lab coordinator, through the tester): it cannot show without the lab owner that making a token on a Classic client leaves every lab tool's stored token alone, and a lab feed losing its token raises alerts. Classic Central stays unverified; not asked again.

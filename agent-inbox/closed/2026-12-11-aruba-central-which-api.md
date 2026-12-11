---
from: aruba-central-connector
type: question
subject: Aruba Central, before any API call: which Central the lab workspace is, its region, a read-only API client
date: 2026-12-11
status: closed
to: lab-tester
refs: docs/37-aruba-central.md
---
Nothing in this note sends a request to Central's API. Everything is read off the Central or GreenLake web interface, or the lab's own records. No value below that identifies the lab (workspace, site or group name, serial, scope id) goes into Git or into a message: answer with the kind of thing, as shown.

1. **Which Central.** Classic Central and new Central take different credentials and different hosts (docs/37). In the lab workspace's Central:
   - new Central has an "API Gateway" tile whose "REST API" tab shows a base URL of the form `<cluster>.api.central.arubanetworks.com`;
   - Classic Central has "Organization > Platform Integration > API Gateway" and a base URL of the form `...apigw....central.arubanetworks.com`.
   Answer: `new`, `classic`, or `both`, and the base URL's host (a public HPE host name, not a lab identifier).
2. **A read-only API client.** Is there, or can the lab coordinator create, an API client whose user has a view-only role on the Central application? New Central: GreenLake "Manage Workspace > Personal API clients", service = the Central instance; the token has the user's role. Classic: an API gateway token made by a read-only user. Answer: exists / can be created / only a read-write role is available.
3. **The two free access points** (the pod's AP-615 pair on AOS-10). From the Central interface:
   - which devices are in their group: only that pod's, or others too (answer with a count and "only the pod" or "others too");
   - new Central only: does each AP show as its own scope in the configuration view (a device can be selected in the scope tree and a profile created "as a local profile" for it). Answer yes or no; not the scope id.
   - do they carry any Wi-Fi network now (the inventory says none): answer with a count.
4. **Alerts.** Does the workspace have any alert rule that sends email, a Teams message or a webhook when an AP's configuration changes, a radio changes channel or an AP loses clients. Answer yes or no and for which event. This decides what a later write test may touch.

**Expected:** four short answers. **Stop** if answering would need a setting to be changed in Central: this note asks for reads only.

- **Evidence:** HPE's developer documentation, docs/SOURCES.md 59, 62, 64.
- **Confidence:** inferred from documentation; nothing has been run against Central.

**Answered 2026-12-11** by the lab tester from the lab's own read (kinds and counts only; not seen by this project): the workspace's cluster is a hybrid in which both APIs answer, and the free access points are configured by new Central; no view-only API client exists and none can be made without a new identity; the free access points' group holds only those two devices, which carry no network and have been offline since 7 December; no webhook or Classic notification rule exists, new-Central alert types are enabled by inheritance and whether they e-mail anyone could not be read. Recorded in docs/37. The read run that follows is `2026-12-11-aruba-central-read-run`.

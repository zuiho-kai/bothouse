# Workspace decisions, local previews and devices

Send a request in the normal owner conversation. For example, ask the role to prepare a short local show about a community garden while keeping work updates private. The lead hands multi-step work to a workspace. The workspace agent decides whether there is a real trade-off, checks existing evidence and chooses complementary projects. Simple requests stay on the direct path.

## Consulting teammates

The agent runs `bothouse relay discuss --board N --focus 'A short live Q&A, B prepared segments, keep work private' --prefer project1,project2` in its assigned workspace. Users do not need to name participants. The bridge requires an active claim and a team-enabled channel. It consults up to two available members in parallel, prefers distinct models and tries another available member if a reply fails. Opposing A and B answers trigger one exchange of evidence within the same 55-second budget. Other answers return directly to the owner for judgment.

The owner compares advice against the original request, records rejected suggestions and reasons, sets priorities and dependencies, then executes and returns the result on the existing task. Delivery and rework use the usual lead acceptance path. A new request revision invalidates pending answers. A saved discussion is private to the local data directory and is reused for unchanged wording. The bridge denies interactive permission prompts during consultation. Use only trusted team members whose runtime policies permit the material, as some backends can run tools without prompting. With no available peers, the owner continues with available evidence and reports any unresolved decision.

## Local stage

Use the [local preview instructions](platforms/livestream.md) and [desktop controls](../plugins/desktop-pet/BOTHOUSE.md). Capture only `/live` and its browser-source audio. The regular work overlay and system audio may contain private messages. The local model must have no tools, retrieval or private history. Test the operator's interrupt, transition and stop controls during a spoken reply. This stage does not publish a stream.

## A paired speaker

Use a dedicated private data directory. On the device service, set the board's `project` to the responding project, `control_owner` to `platform:user_id` and the control socket to the absolute path `<bridge-data-dir>/run/iot.sock`. The directory must be owned by the service account with mode `0700`. Use the simulated board for rehearsal and keep real hardware disabled. The bridge uses the current human turn to identify the caller. A scheduled workspace, relay or viewer cannot inherit the owner's device permissions.

When the owner explicitly asks, the role runs `bothouse iot demo status`, `bothouse iot demo set_volume 30` or `bothouse iot demo stop`. A successful volume change includes the previous value and a matching fresh reading. To restore it, request a new authorized change to that value. An unconfirmed change requires a fresh status query. Offline requests are never queued. Stop interrupts local playback, with no physical silence acknowledgement.

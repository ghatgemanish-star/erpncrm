# WhatsApp Sales CRM — ERPnCRM

A sales-focused CRM module designed to capture enquiries, manage opportunities, schedule follow-ups and measure revenue. This is an initial frontend prototype, not a live WhatsApp integration.

## Run the demo
Open `index.html` in a browser, or enable GitHub Pages for the repository and visit:

`https://ghatgemanish-star.github.io/ERPnCRM/whatsapp-crm/`

The prototype stores sample and entered records in browser localStorage. It includes:
- Revenue dashboard and sales funnel
- Lead capture, search, editing and pipeline stages
- Follow-up date tracking and action list
- Customer directory and source reporting
- Campaign and automation blueprints
- JSON backup and restore

## WhatsApp integration: important distinction

This project references [whatsmeow](https://github.com/tulir/whatsmeow), a Go library implementing the WhatsApp Web multi-device protocol. It is **not** the official WhatsApp Business Platform API. WhatsApp may change the private protocol, and unofficial automation can carry account restriction, reliability and support risks. Do not use it for unsolicited bulk messaging or to evade platform controls.

For a production business CRM, the recommended integration is the official [WhatsApp Business Platform](https://business.whatsapp.com/) / Cloud API. If you deliberately choose whatsmeow for a controlled internal prototype, isolate it in a private Go service and accept that it is unsupported by Meta.

## Production architecture

- Web app: this CRM UI, upgraded to authenticated multi-user application
- API: Go service; adapter interface for WhatsApp transport
- Database: PostgreSQL for tenants, branches, users, contacts, consent, conversations, messages, leads, tasks, orders and audit events
- Queue: durable jobs for reminders and outbound messages, with retries, idempotency and rate limits
- WhatsApp adapter: prefer official Cloud API; optional isolated whatsmeow adapter for explicitly accepted experimental use
- Security: HTTPS, encrypted secrets, role-based access, branch scoping, audit logs, backups and retention controls

## Required production workflows

1. Capture inbound message / web form / manual lead.
2. Match or create contact using normalized phone number.
3. Record source, consent evidence and timestamp.
4. Assign owner and create a follow-up task.
5. Let the salesperson review and respond; provide human handoff.
6. Track stage changes, quote, order, payment and attributed revenue.
7. Enforce opt-out, approved templates and platform messaging windows before sending.

## WhatsApp policy and customer consent

Use clear opt-in for business-initiated messaging, honor opt-outs promptly, send relevant expected messages, and maintain a human escalation path. Under WhatsApp Business Platform policy, business-initiated conversations require approved templates; free-form replies are allowed in the 24-hour customer service window after a user message. Review the current [WhatsApp Business Messaging Policy](https://whatsappbusiness.com/policy/) before launch. This frontend does not send WhatsApp messages.

## Deployment

1. Merge the feature branch `feature/whatsapp-sales-crm` into `main` after review.
2. In GitHub, open **Settings → Pages** and set source to **Deploy from a branch**, branch `main`, folder `/ (root)` if you want to retain the existing business dashboard as the homepage.
3. The CRM demo is then available at `https://ghatgemanish-star.github.io/ERPnCRM/whatsapp-crm/`.
4. GitHub Pages hosts only the static demo. It cannot host the Go WhatsApp service or PostgreSQL database. Deploy those separately on a private HTTPS-capable server/container platform and configure secrets as environment variables.

## Current limitations

- No live WhatsApp connection, QR pairing, inbound webhook, outbound delivery or template management
- No shared database, login, multi-user access or branch permissions
- No live campaign sending, AI provider, payment gateway or order integration
- Browser-only demo data; do not enter confidential customer data

## License

The whatsmeow library is separately licensed under MPL-2.0. Review its license and preserve required notices if you distribute code that incorporates it. This CRM's own licensing should be selected by the repository owner.

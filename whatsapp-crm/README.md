# ERPnCRM WhatsApp Sales CRM — Version 2

This folder contains the full-stack V2 service. It uses Go + whatsmeow for the live WhatsApp Web multi-device connection, PostgreSQL for CRM and WhatsApp session storage, and a browser UI served by the Go backend.

## Included
- Live WhatsApp connection with QR pairing, persistent device session and reconnect on restart.
- Inbound message event handler, conversation inbox and CRM lead capture.
- Outbound inbox replies, with opt-in / opt-out checks.
- AI sales replies through an OpenAI-compatible chat-completions endpoint. AI is off by default.
- Scheduled follow-up messages for due leads with recorded WhatsApp opt-in; one send per due follow-up.
- PostgreSQL leads, conversations, messages, users, orders, audit logs and WhatsApp session tables.
- JWT login, bcrypt password hashing and admin / manager / sales / viewer roles.
- Paid-order records linked to leads and acquisition source for revenue attribution.
- Docker Compose deployment with persistent PostgreSQL storage.

## Deploy on a Linux VPS
1. Install Docker Engine and the Docker Compose plugin.
2. Clone the repository and enter the whatsapp-crm folder:
   git clone https://github.com/ghatgemanish-star/ERPnCRM.git
   cd ERPnCRM/whatsapp-crm
3. Copy .env.example to .env. Set a unique long POSTGRES_PASSWORD, a random JWT_SECRET (at least 32 characters), and a strong BOOTSTRAP_PASSWORD (at least 12 characters). Use URL-safe characters in the database password.
4. Start the stack: docker compose up -d --build
5. Put Caddy, Nginx or another TLS reverse proxy in front of 127.0.0.1:8080. Do not expose the app over plain public HTTP.
6. Open your HTTPS site and sign in using BOOTSTRAP_EMAIL / BOOTSTRAP_PASSWORD.
7. Open Connections & AI → Start QR pairing. In WhatsApp on the business phone choose Linked devices → Link a device and scan the QR. Keep the VPS and PostgreSQL volume running to retain the session.
8. Optional AI: set AI_API_KEY, AI_BASE_URL and AI_MODEL in .env, recreate the app, then enable auto-replies in the UI.

## Add users
Sign in as admin and call the protected endpoint with the admin bearer token:

    curl -X POST https://YOUR-HOST/api/auth/users -H 'Authorization: Bearer YOUR_ADMIN_TOKEN' -H 'Content-Type: application/json' -d '{"name":"Sales User","email":"sales@yourbusiness.in","password":"Use-A-Unique-12char-Password","role":"sales","branch":"Pune"}'

Roles: admin, manager, sales, viewer. User creation is admin-only.

## API quick reference
- POST /api/auth/login, GET /api/auth/me
- GET /api/dashboard
- GET|POST /api/leads, PATCH /api/leads/{id}
- GET /api/conversations, GET /api/conversations/{phone}/messages
- POST /api/messages/send
- GET /api/whatsapp/status, GET /api/whatsapp/qr, POST /api/whatsapp/connect, POST /api/whatsapp/disconnect
- GET /api/settings, PATCH /api/settings/ai, POST /api/ai/draft
- GET|POST /api/orders

## Important deployment and WhatsApp notes
- This uses the unofficial WhatsApp Web multi-device protocol through https://github.com/tulir/whatsmeow, not the official WhatsApp Business Platform. Protocol changes can break pairing or messaging, and WhatsApp may restrict accounts using unofficial clients. Use a dedicated business number and accept this operational risk.
- Only send proactive follow-ups to leads with recorded WhatsApp opt-in. The app blocks sends after a STOP / UNSUBSCRIBE opt-out. Respect local privacy, telemarketing and messaging laws.
- The AI auto-replier only responds to inbound messages. It must not invent prices, stock, delivery dates or guarantees. Human sales staff should take over sensitive or uncertain enquiries.
- Keep .env, database backups, QR codes and WhatsApp session credentials private. Configure encrypted backups, TLS, firewall rules, monitoring and a tested restore process.
- Do not run multiple app replicas against the same WhatsApp device session. Run one active WhatsApp worker per linked account.
- GitHub Pages / static hosting cannot run this Go service or maintain a WhatsApp session. Deploy the full Docker stack on a VPS or container host.

## Verification status
The repository contains the implementation and Docker deployment files. A successful live WhatsApp connection, account pairing, real delivery, AI-provider response and actual paid-order attribution still require deployment credentials, a business WhatsApp phone, and end-to-end testing in your environment.
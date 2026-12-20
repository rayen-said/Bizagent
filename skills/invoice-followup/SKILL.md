---
name: invoice-followup
description: Track overdue accounts receivable invoices by aging bucket and draft Tier 1 Gmail payment reminders.
tags: [invoice, overdue, accounts-receivable, ar, reminder, gmail, collections, billing]
---

# Overdue Invoice Follow-Up Playbook

## Workflow
1. Query open invoices using `quickbooks_list_invoices` (or local SQLite books) and categorize into aging buckets:
   - **1-15 days overdue:** Friendly courtesy reminder.
   - **16-30 days overdue:** Firm payment request referencing invoice number and due date.
   - **31+ days overdue:** Escalation notice requesting immediate payment schedule or phone review.
2. Look up customer contact details in HubSpot (`hubspot_search_contacts`) before drafting outreach.
3. For each customer requiring outreach, propose a `gmail_send_email` call (Tier 1 approval required — never send without explicit user review in the Go TUI).
4. Include invoice ID, amount due, original due date, and payment instructions in every reminder draft.

---
name: expense-categorization
description: Categorize small-business expenses from bank CSVs or PDF receipts into standard chart-of-accounts categories for tax preparation.
tags: [expense, categorization, receipt, pdf, tax, bookkeeping, chart-of-accounts, saas, payroll]
---

# Small-Business Expense Categorization Playbook

## Standard Categories
- **Payroll & Benefits:** Gusto, ADP, contractor disbursements.
- **Cloud & Software (SaaS):** AWS, GCP, Google Workspace, HubSpot, QuickBooks, GitHub.
- **Cost of Goods Sold (COGS):** Raw materials, wholesale suppliers, packaging, freight.
- **Facilities & Utilities:** Rent, electricity, internet, insurance.
- **Marketing & Advertising:** Paid ads, print materials, sponsorships.

## Workflow
1. Extract transaction rows via `csv_extract` or receipt text via `pdf_extract`.
2. Assign each vendor to a standard category and note any uncategorized or unusually large one-off charges (> 2x monthly vendor average).
3. Present a Markdown table of Category, Transaction Count, Total USD, and Tax Notes.

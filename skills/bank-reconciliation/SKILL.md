---
name: bank-reconciliation
description: Reconcile bank statement CSV transactions against accounting ledger or QuickBooks invoices and flag discrepancies.
tags: [reconciliation, bank, statement, csv, quickbooks, ledger, discrepancies, duplicates]
---

# Bank Statement & Ledger Reconciliation Playbook

## Workflow
1. Extract the bank statement CSV using `csv_extract` (grouped by vendor or category to verify net inflow/outflow totals).
2. Retrieve open/paid invoices or ledger entries via `quickbooks_list_invoices` or `sqlite_query`.
3. Match bank credits against paid customer invoices and bank debits against vendor bills by date window (+/- 5 business days) and exact amount.
4. Flag:
   - **Duplicate charges:** Same vendor and exact amount within 48 hours.
   - **Unmatched deposits or withdrawals:** Missing corresponding ledger record.
   - **Bank/processor fees:** Stripe/card fees causing net deposit variance.
5. Output a concise Markdown reconciliation table showing Matched Total, Unmatched Variance, and Recommended Follow-Up Actions.

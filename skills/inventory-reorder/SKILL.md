---
name: inventory-reorder
description: Audit Odoo ERP stock levels against reorder thresholds and draft supplier purchase orders with Tier 1/Tier 2 spend controls.
tags: [inventory, reorder, stock, odoo, erp, supplier, purchase-order, sku, warehouse]
---

# ERP Inventory Reorder Playbook

## Workflow
1. Inspect current stock quantities using `odoo_check_inventory`.
2. Flag SKUs below safety stock thresholds (default: `< 15` units on hand unless specified in `profile.md`).
3. Estimate reorder quantities and total PO cost before proposing `odoo_create_purchase_order`.
4. Note permission escalation: POs under `$1,000` require Tier 1 `[y/N/edit]` confirmation; POs `>= $1,000` automatically escalate to Tier 2 explicit phrase/PIN signoff.

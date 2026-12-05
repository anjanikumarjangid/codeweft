package com.shop.ledger;

import java.util.List;

/** Records orders and what happens to them. */
public class Ledger {
    private final OrderRecordRepository records;
    private final AuditEventRepository audit;

    public Ledger(OrderRecordRepository records, AuditEventRepository audit) {
        this.records = records;
        this.audit = audit;
    }

    public void record(OrderRecord order) {
        records.save(order);
        audit.insert(new AuditEvent());
    }

    public List<OrderRecord> forCustomer(String customerId) {
        return records.findByCustomerId(customerId);
    }

    public void paid(String id) {
        records.markPaid(id);
    }

    public long count() {
        return records.count();
    }

    public List<Object[]> lineItems(String customerId) {
        return records.lines(customerId);
    }
}

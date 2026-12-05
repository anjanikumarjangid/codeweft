package com.shop.ledger;

import java.util.List;
import java.util.function.Consumer;

/** Works with invoices through their generated members. */
class InvoiceService {
    long total(List<Invoice> invoices) {
        return invoices.stream().mapToLong(Invoice::getCents).sum();
    }

    Invoice draft(String id) {
        return Invoice.builder().id(id).cents(0).build();
    }

    void pay(Invoice invoice) {
        invoice.setPaid(true);
        audit(invoice);
    }

    boolean settled(Invoice invoice) {
        return invoice.isPaid();
    }

    String customerName(Invoice invoice) {
        return invoice.getCustomer().getName();
    }

    void later(Invoice invoice) {
        Runnable job = new Runnable() {
            @Override
            public void run() {
                pay(invoice);
            }
        };
        job.run();
    }

    Consumer<Invoice> payer() {
        return this::pay;
    }

    private void audit(Invoice invoice) {
    }
}

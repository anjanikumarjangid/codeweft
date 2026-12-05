package com.shop.ledger;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Optional;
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

    /** Values out of generic types: an Optional, a list, a map, a lambda. */
    String firstCustomer(Optional<Invoice> found, List<Invoice> invoices, Map<String, Invoice> byId) {
        invoices.forEach(i -> i.setPaid(true));
        for (var i : byId.values()) {
            audit(i);
        }
        byId.forEach((id, i) -> i.getCustomer());
        return found.get().getCustomer().getName() + byId.get("a").getId();
    }

    long firstCents(Batch<Invoice> batch) {
        return batch.first().getCents() + batch.items().get(0).getCents();
    }
}

/** Items of a type its user picks. */
class Batch<T> {
    private final List<T> items = new ArrayList<>();

    List<T> items() {
        return items;
    }

    T first() {
        return items.get(0);
    }
}

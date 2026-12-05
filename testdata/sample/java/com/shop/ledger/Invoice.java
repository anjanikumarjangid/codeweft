package com.shop.ledger;

import java.util.ArrayList;
import java.util.List;
import lombok.AllArgsConstructor;
import lombok.Builder;
import lombok.Data;
import lombok.NoArgsConstructor;

/** An invoice, its accessors and builder written by Lombok. */
@Data
@Builder
@NoArgsConstructor
@AllArgsConstructor
public class Invoice {
    private String id;
    private long cents;
    private boolean paid;
    private Customer customer;
    private final List<String> notes = new ArrayList<>();

    /** Written out, so Lombok leaves it alone. */
    public String getId() {
        return id == null ? "draft" : id;
    }
}

/** Who an invoice is for. */
@lombok.Value
class Customer {
    String name;
}

package com.shop.ledger;

import jakarta.persistence.Entity;
import jakarta.persistence.Id;
import jakarta.persistence.Table;

/** An order as stored in the database. */
@Entity
@Table(name = "orders")
public class OrderRecord {
    @Id
    String id;
    String customerId;
    long total;
    String status;
}

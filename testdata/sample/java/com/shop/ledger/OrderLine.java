package com.shop.ledger;

import jakarta.persistence.Entity;
import jakarta.persistence.Id;

/** One line of an order, in the table Spring names order_line. */
@Entity
public class OrderLine {
    @Id
    String id;
    String orderId;
}

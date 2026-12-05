package com.shop.ledger;

import org.springframework.data.mongodb.core.mapping.Document;

/** A receipt sent to a customer, stored as a document. */
@Document("receipts")
public class Receipt {
    String id;
}

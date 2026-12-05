package com.shop.ledger;

import org.springframework.data.mongodb.repository.MongoRepository;

/** Stores receipts. */
interface ReceiptRepository extends MongoRepository<Receipt, String> {
}

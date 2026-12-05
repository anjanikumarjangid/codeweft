package com.shop.ledger;

import org.springframework.data.mongodb.core.mapping.Document;
import org.springframework.data.mongodb.repository.MongoRepository;

/** Something that happened to an order, kept in MongoDB. */
@Document(collection = "audit_events")
public class AuditEvent {
    String orderId;
}

/** Stores audit events. */
interface AuditEventRepository extends MongoRepository<AuditEvent, String> {
}

package com.shop.ledger;

import jakarta.persistence.MappedSuperclass;
import lombok.Getter;
import lombok.experimental.SuperBuilder;

/** Who changed a stored record: its getters and builder come from Lombok. */
@MappedSuperclass
@Getter
@SuperBuilder
public abstract class Audited {
    private String createdBy;
}

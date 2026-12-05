package com.shop.ledger;

import jakarta.persistence.Entity;
import jakarta.persistence.Table;
import lombok.Getter;
import lombok.experimental.SuperBuilder;

/** Money paid back, with the audit fields of its superclass. */
@Entity
@Table(name = "refunds")
@Getter
@SuperBuilder
public class Refund extends Audited {
    private long cents;
}

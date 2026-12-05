package com.shop.ledger;

import lombok.Builder;
import lombok.Getter;

/** A payout, built through a constructor that Lombok's @Builder wraps. */
@Getter
public class Payout {
    private final String account;
    private final long cents;

    @Builder(builderMethodName = "to", toBuilder = true)
    Payout(String account, long cents) {
        this.account = account;
        this.cents = cents;
    }
}

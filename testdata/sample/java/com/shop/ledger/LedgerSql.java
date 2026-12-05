package com.shop.ledger;

/** Queries shared by repositories. */
public final class LedgerSql {
    public static final String RECENT_REFUNDS = "SELECT * FROM refunds WHERE created_at BETWEEN :from AND :to";

    private LedgerSql() {
    }
}

package com.shop.ledger;

import java.time.Instant;
import java.util.List;
import org.springframework.data.jpa.repository.Query;

/** Stores refunds through the ledger's base repository. */
interface RefundRepository extends LedgerRepository<Refund> {
    @Query(value = LedgerSql.RECENT_REFUNDS, nativeQuery = true)
    List<Refund> recent(Instant from, Instant to);

    List<Refund> criteriaSearch(String text);
}

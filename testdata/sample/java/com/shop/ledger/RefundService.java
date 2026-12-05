package com.shop.ledger;

import java.time.Instant;
import lombok.extern.slf4j.Slf4j;

/** Refunds orders: Lombok's builders, inherited getters and logger. */
@Slf4j
class RefundService {
    private final RefundRepository refunds;
    private final ReceiptRepository receipts;

    RefundService(RefundRepository refunds, ReceiptRepository receipts) {
        this.refunds = refunds;
        this.receipts = receipts;
    }

    Refund refund(long cents) {
        Refund r = Refund.builder().cents(cents).createdBy("desk").build();
        log.info("refund by {}", r.getCreatedBy());
        receipts.save(new Receipt());
        return refunds.save(r);
    }

    long recent(Instant from, Instant to) {
        return refunds.recent(from, to).size() + refunds.criteriaSearch("late").size();
    }

    Payout payout(String account) {
        return Payout.to().account(account).cents(100).build().toBuilder().cents(50).build();
    }
}

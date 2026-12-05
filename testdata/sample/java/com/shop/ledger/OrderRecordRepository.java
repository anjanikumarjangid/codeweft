package com.shop.ledger;

import java.util.List;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Modifying;
import org.springframework.data.jpa.repository.Query;

/** Stores orders. */
interface OrderRecordRepository extends JpaRepository<OrderRecord, String> {
    List<OrderRecord> findByCustomerId(String customerId);

    /** Orders above a total, in JPQL: by entity name. */
    @Query("SELECT o FROM OrderRecord o JOIN o.lines l WHERE o.total > :min")
    List<OrderRecord> large(long min);

    @Modifying
    @Query(value = "UPDATE orders SET status = 'PAID' WHERE id = ?1", nativeQuery = true)
    int markPaid(String id);

    @Query(value = "SELECT l.* FROM order_line l JOIN orders o ON o.id = l.order_id WHERE o.customer_id = ?1",
            nativeQuery = true)
    List<Object[]> lines(String customerId);
}

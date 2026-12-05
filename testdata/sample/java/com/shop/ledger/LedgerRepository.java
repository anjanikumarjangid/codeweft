package com.shop.ledger;

import org.springframework.data.jpa.repository.JpaRepository;

/** The ledger's own base for repositories: the entity is a type parameter. */
public interface LedgerRepository<T> extends JpaRepository<T, Long> {
}

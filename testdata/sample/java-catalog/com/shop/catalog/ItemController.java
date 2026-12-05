package com.shop.catalog;

import static com.shop.catalog.CatalogPaths.ITEM;

import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

/** Catalog items, with paths from constants. */
@RestController
@RequestMapping(V1)
public class ItemController implements Versioned {
    @GetMapping(value = ITEM, produces = "application/json")
    public Item get(@PathVariable String id) {
        return new Item(id);
    }

    @PostMapping(path = CatalogPaths.ITEMS, consumes = "application/json")
    public Item create(@RequestBody Item item) {
        return item;
    }

    /** An item for sale. */
    public record Item(String id) {}
}

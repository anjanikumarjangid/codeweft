package com.shop.stock;

import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

/** Stock levels, on the same path as catalog items. */
@RestController
@RequestMapping("/v1/items")
public class StockController {
    @GetMapping("/{id}")
    public int level(@PathVariable String id) {
        return 0;
    }
}

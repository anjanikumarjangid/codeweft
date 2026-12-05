package com.shop.stock;

import org.springframework.cloud.openfeign.FeignClient;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.client.RestTemplate;

/** Calls the catalog service by name. */
class CatalogClient {
    private final RestTemplate rest = new RestTemplate();

    String item(String id) {
        return rest.getForObject("http://catalog/api/v1/items/" + id, String.class);
    }

    /** No service named: any service serving the path. */
    String anywhere(String id) {
        return rest.getForObject("/api/v1/items/" + id, String.class);
    }
}

/** The catalog service, through Feign. */
@FeignClient(name = "catalog")
interface CatalogApi {
    @GetMapping("/api/v1/items/{id}")
    String item(@PathVariable String id);
}

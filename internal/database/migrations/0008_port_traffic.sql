-- One local interface per UTC minute. No device FK: a traffic sample belongs
-- to the host interface, including before discovery has assigned it a row.
CREATE TABLE port_traffic (
    interface_name TEXT NOT NULL,
    end_ms         INTEGER NOT NULL,
    interval_ms    INTEGER NOT NULL CHECK (interval_ms > 0),
    rx_bps         REAL NOT NULL CHECK (rx_bps >= 0),
    tx_bps         REAL NOT NULL CHECK (tx_bps >= 0),
    PRIMARY KEY (interface_name, end_ms)
) WITHOUT ROWID;
CREATE INDEX idx_port_traffic_end ON port_traffic(end_ms);

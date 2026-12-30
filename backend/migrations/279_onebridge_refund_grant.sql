-- A refund takes back the grant an order came with in the proportion of the
-- cash returned: the product's own grant as well as a coupon's. Until now only
-- the coupon's share came back, so a product that carries a grant could be
-- bought, its grant spent and the cash refunded in full.
--
-- grant_units is the share of the order's whole grant a refund takes back. The
-- column held the coupon's share alone and keeps those values: the orders
-- refunded so far carried no other grant.
ALTER TABLE ob_refunds RENAME COLUMN coupon_grant_units TO grant_units;
ALTER TABLE ob_refunds RENAME CONSTRAINT ob_refunds_coupon_grant_units_check TO ob_refunds_grant_units_check;

-- Requests spend the grant before paid credit, so part of that share may be
-- gone by the time of the refund. The paid balance covers what the grant
-- bucket cannot return, and grant_from_paid is that part. A refund therefore
-- holds paid_units + grant_from_paid of paid credit and
-- grant_units - grant_from_paid of grant.
ALTER TABLE ob_refunds ADD COLUMN grant_from_paid BIGINT NOT NULL DEFAULT 0
    CHECK (grant_from_paid BETWEEN 0 AND grant_units);

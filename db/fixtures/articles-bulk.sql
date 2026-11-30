-- Disposable test data only. Duplicate titles exercise keyset pagination ties;
-- every fifth row is restricted so policy row predicates change counts.
INSERT INTO reference.articles (title, body, author_id, restricted)
SELECT (ARRAY['Field notes', 'Research digest', 'Weekly update'])[1 + n % 3],
       'Bulk body ' || n,
       1 + n % 2,
       n % 5 = 0
FROM generate_series(1, 60) AS n;

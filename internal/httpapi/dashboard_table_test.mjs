import { test } from 'node:test';
import assert from 'node:assert/strict';
import { CursorTable } from './dashboard/table-view.js';

function fetchRows(data, cursor, ascending) {
  return data.filter(row => cursor === 0 || (ascending ? row.id > cursor : row.id < cursor)).slice(0, 50);
}

for (const ascending of [true, false]) {
  for (const size of [10, 20, 50]) {
    test(`cursor pages: ${ascending ? 'ascending' : 'descending'}, ${size} rows`, () => {
      const data = Array.from({ length: 137 }, (_, i) => ({ id: i + 1 }));
      if (!ascending) data.reverse();
      const pagination = new CursorTable(size);
      const seen = [];
      let count = 0;
      do {
        const response = fetchRows(data, pagination.before, ascending);
        const more = response.length === 50 && fetchRows(data, response.at(-1).id, ascending).length > 0;
        const rows = pagination.display(response, { more });
        assert.ok(rows.length <= size);
        seen.push(...rows.map(row => row.id));
        count++;
      } while (pagination.move('next'));
      assert.deepEqual(seen, data.map(row => row.id), 'no omissions or duplicates');
      assert.equal(count, Math.ceil(data.length / size));
      assert.equal(pagination.number, count);
      assert.equal(pagination.move('previous'), count > 1);
      const previous = pagination.display(fetchRows(data, pagination.before, ascending));
      assert.equal(previous[0].id, data[(count - 2) * size].id);
    });
  }
}

test('exactly 50 rows does not expose a phantom next page', () => {
  const pagination = new CursorTable(50);
  pagination.display(Array.from({ length: 50 }, (_, i) => ({ id: i + 1 })));
  assert.equal(pagination.next, 0);
  assert.equal(pagination.move('next'), false);
});

test('page size change clears cursor history and starts on page one', () => {
  const pagination = new CursorTable(10);
  pagination.display(Array.from({ length: 50 }, (_, i) => ({ id: i + 1 })));
  pagination.move('next');
  assert.equal(pagination.before, 10);
  assert.equal(pagination.move('size', 20), true);
  assert.equal(pagination.before, 0);
  assert.equal(pagination.number, 1);
  assert.equal(pagination.canPrevious, false);
  assert.equal(pagination.size, 20);
});

test('reminder lists use order_id as the cursor, not id', () => {
  const pagination = new CursorTable(10);
  const rows = Array.from({ length: 11 }, (_, i) => ({ order_id: 99 - i }));
  assert.equal(pagination.display(rows, { id: row => row.order_id }).length, 10);
  assert.equal(pagination.next, 90);
});

test('restore a failed navigation without corrupting cursor state', () => {
  const pagination = new CursorTable(10);
  pagination.display(Array.from({ length: 50 }, (_, i) => ({ id: i + 1 })));
  const old = pagination.snapshot();
  pagination.move('next');
  pagination.restore(old);
  assert.equal(pagination.number, 1);
  assert.equal(pagination.next, 10);
  assert.equal(pagination.count, 10);
});

test('empty table remains at record count zero', () => {
  const pagination = new CursorTable();
  assert.deepEqual(pagination.display([]), []);
  assert.equal(pagination.count, 0);
  assert.equal(pagination.next, 0);
});

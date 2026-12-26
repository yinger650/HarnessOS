import type { Worker, Page } from "../contracts/types.gen.js"
import { fixtures } from "./examples.gen.js"

const [worker, job, managed, snapshot] = fixtures
const {onePage, ...missingPage} = worker
// @ts-expect-error A native AI worker cannot omit its page.
const invalid: Worker = missingPage
const waiting: Page = {source: "native", revision: 0, freshness: "waiting", snapshot: null}
if (waiting.snapshot !== null || job.id !== snapshot.serviceId) throw Error("unexpected projection")
console.log(JSON.stringify([worker, job, managed, snapshot]))

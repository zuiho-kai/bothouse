import { createNativeQueue } from './queue.mjs'

// The native host owns the database lifetime and serializes calls into this context.
const dispatch = createNativeQueue(globalThis.nativeDB)
globalThis.nextDispatch = json => JSON.stringify(dispatch(JSON.parse(json)))

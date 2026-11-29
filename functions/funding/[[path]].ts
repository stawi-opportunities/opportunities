// /funding/<slug>/: server-rendered funding page (see _lib/detail.ts).
import { detailHandler } from '../_lib/detail';

export const onRequest = detailHandler('funding');

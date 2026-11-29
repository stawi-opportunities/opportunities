// /tenders/<slug>/: server-rendered tender page (see _lib/detail.ts).
import { detailHandler } from '../_lib/detail';

export const onRequest = detailHandler('tender');

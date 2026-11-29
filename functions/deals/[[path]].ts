// /deals/<slug>/: server-rendered deal page (see _lib/detail.ts).
import { detailHandler } from '../_lib/detail';

export const onRequest = detailHandler('deal');

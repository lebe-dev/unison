#ifndef UNISON_DARWIN_BLUETOOTH_BRIDGE_H
#define UNISON_DARWIN_BLUETOOTH_BRIDGE_H

#include <stdint.h>

/* Ends of a link. The control queue carries the indications of the control
   characteristic of a central-only link. */
#define UNBT_SIDE_CENTRAL 0
#define UNBT_SIDE_PERIPHERAL 1
#define UNBT_SIDE_CONTROL 2

/* Result codes of the bridge functions. */
#define UNBT_OK 0
#define UNBT_ERR_CLOSED -1
#define UNBT_ERR_TIMEOUT -2
#define UNBT_ERR_STATE -3

/* unbt_link_open starts a peripheral and a central in one process, waits until
   the central subscribes to the downlink characteristic, and reports the
   setup time in microseconds, the largest central write length and the ATT
   payload the peer announced in its handshake answer. */
int unbt_link_open(int link_id, int timeout_ms, int64_t *setup_us, int *max_write, int *peer_payload);

/* unbt_link_write sends one fragment to one side of the link and returns when
   the controller accepted it. */
int unbt_link_write(int link_id, int side, const void *data, int len, int timeout_ms);

/* unbt_link_read copies the next fragment for one side into buf. It returns the
   number of bytes copied, UNBT_ERR_TIMEOUT when no fragment arrived in time, or
   UNBT_ERR_CLOSED when the link is closed. */
int unbt_link_read(int link_id, int side, void *buf, int cap, int timeout_ms);

/* unbt_central_open starts only the central of a terminal-free link and waits
   until the downlink and the control characteristics are subscribed. It reports
   the same values as unbt_link_open. */
int unbt_central_open(int link_id, int timeout_ms, int64_t *setup_us, int *max_write);

/* unbt_central_control writes one control message with a response and waits for
   the write callback. */
int unbt_central_control(int link_id, const void *data, int len, int timeout_ms);

/* unbt_link_close stops the link and waits until its serial queue is drained. */
void unbt_link_close(int link_id);

/* unbt_link_reason copies the text of the last failure of a link into buf as a
   NUL-terminated string and returns its length. */
int unbt_link_reason(int link_id, char *buf, int cap);

#endif

#ifndef UNISON_DARWIN_BLUETOOTH_PLATFORM_BRIDGE_H
#define UNISON_DARWIN_BLUETOOTH_PLATFORM_BRIDGE_H

/* Service and characteristics of the project GATT contract. */
#define UNBTP_SERVICE_UUID "7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a01"
#define UNBTP_METADATA_UUID "7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a02"
#define UNBTP_UPLINK_UUID "7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a03"
#define UNBTP_DOWNLINK_UUID "7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a04"
#define UNBTP_CONTROL_UUID "7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a05"

/* Result codes of the bridge. */
#define UNBTP_OK 0
#define UNBTP_ERR_CLOSED -1
#define UNBTP_ERR_TIMEOUT -2
#define UNBTP_ERR_BUSY -3
#define UNBTP_ERR_OFF -4
#define UNBTP_ERR_PERMISSION -5
#define UNBTP_ERR_UNSUPPORTED -6
#define UNBTP_ERR_LINK -7

/* States of one CoreBluetooth manager. */
#define UNBTP_STATE_UNKNOWN 0
#define UNBTP_STATE_OFF 1
#define UNBTP_STATE_ON 2
#define UNBTP_STATE_UNSUPPORTED 3
#define UNBTP_STATE_UNAUTHORIZED 4
#define UNBTP_STATE_RESETTING 5

/* unbtp_state returns the manager states. The first call opens the managers of
   the process. */
void unbtp_state(int *central, int *peripheral);

/* unbtp_open starts a session, publishes the service and waits until both
   managers are ready. It returns a state error when the radio cannot serve
   the session. */
int unbtp_open(const void *metadata, int len, int advertise, int timeout_ms);

/* unbtp_close stops the session, closes every link and drains the queue. */
void unbtp_close(void);

/* unbtp_set_metadata replaces the metadata record of the peripheral. */
int unbtp_set_metadata(const void *metadata, int len);

/* unbtp_scan_start and unbtp_scan_stop bound a discovery burst. */
int unbtp_scan_start(void);
int unbtp_scan_stop(void);

/* unbtp_next_candidate copies the next candidate into the buffers. It returns
   UNBTP_OK, UNBTP_ERR_TIMEOUT, or UNBTP_ERR_CLOSED. */
int unbtp_next_candidate(char *id, int id_cap, void *metadata, int meta_cap, int *meta_len,
                         int timeout_ms);

/* unbtp_connect opens a link to a peer of a discovery burst and reports its
   handle and its ATT payload. */
int unbtp_connect(const char *id, int timeout_ms, int *link_id, int *mtu);

/* unbtp_accept returns one inbound link with the peer identity and its ATT
   payload. */
int unbtp_accept(int timeout_ms, char *id, int id_cap, int *link_id, int *mtu);

/* unbtp_link_read copies the next fragment of a link into buf. It returns the
   number of bytes, UNBTP_ERR_TIMEOUT, UNBTP_ERR_CLOSED, or UNBTP_ERR_LINK. */
int unbtp_link_read(int link_id, void *buf, int cap, int timeout_ms);

/* unbtp_link_write hands one fragment to the controller and waits for room
   when the controller is full. */
int unbtp_link_write(int link_id, const void *data, int len, int timeout_ms);

/* unbtp_link_close closes one link and releases its hardware handle. */
void unbtp_link_close(int link_id);

#endif

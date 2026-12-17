// CoreBluetooth backend of the Bluetooth bearer. One process owns one central
// manager and one peripheral manager on a single serial dispatch queue. Every C
// function is a synchronous call from Go: the framework callbacks fill bounded
// queues, and Go drains them through the functions below, so no callback runs
// Go code and nothing is delivered after unbtp_close returns.

#import "bridge.h"

#import <CoreBluetooth/CoreBluetooth.h>
#import <Foundation/Foundation.h>

#include <string.h>

// Service and characteristics of the project GATT contract.
static NSString *const UNBTPServiceUUID = @UNBTP_SERVICE_UUID;
static NSString *const UNBTPMetadataUUID = @UNBTP_METADATA_UUID;
static NSString *const UNBTPUplinkUUID = @UNBTP_UPLINK_UUID;
static NSString *const UNBTPDownlinkUUID = @UNBTP_DOWNLINK_UUID;
static NSString *const UNBTPControlUUID = @UNBTP_CONTROL_UUID;

// Control message of the fragment protocol.
static const uint8_t UNBTPControlMTUReport = 0x04;

// Limits of the fragment protocol and of the bridge queues.
static const int UNBTPMinPayload = 20;
static const int UNBTPMaxPayload = 512;
static const int UNBTPMaxMetadata = 256;
static const int UNBTPInboundLimit = 64;
static const int UNBTPCandidateLimit = 16;
static const int UNBTPPeerLimit = 8;
static const int UNBTPReadLimit = 4;

// Timing of the bridge.
static const NSTimeInterval UNBTPMetadataRate = 3.0;
static const NSTimeInterval UNBTPMetadataTimeout = 5.0;
static const NSTimeInterval UNBTPMTUTimeout = 5.0;

static char UNBTPQueueKey;

static int UNBTPStateCode(CBManagerState state);
static void UNBTPCopyString(NSString *value, char *buf, int cap);

@class UNBTPHost, UNBTPLink, UNBTPCentralLink, UNBTPPeripheralLink, UNBTPPeer;

// UNBTPPeer is one remote device seen by the managers. The peer ID is a short
// in-process label; the hardware identifier never leaves this file.
@interface UNBTPPeer : NSObject
@property(nonatomic, copy) NSString *peerID;
@property(nonatomic, strong) CBPeripheral *peripheral;
@property(nonatomic, strong) NSData *metadata;
@property(nonatomic, strong) NSData *pendingMetadata;
@property(nonatomic, assign) NSTimeInterval lastRead;
@property(nonatomic, assign) BOOL reading;
@property(nonatomic, assign) NSUInteger generation;
@end

@implementation UNBTPPeer
@end

// UNBTPLink is one open GATT connection. Its queue of inbound fragments and its
// closed flag are guarded by the condition of the host.
@interface UNBTPLink : NSObject
@property(nonatomic, readonly) int handle;
@property(nonatomic, readonly, copy) NSString *peerID;
@property(nonatomic, weak) UNBTPHost *host;
@property(nonatomic, assign) BOOL closed;
@property(nonatomic, assign) BOOL lost;
@property(nonatomic, assign) int mtu;
@property(nonatomic, strong) NSMutableArray<NSData *> *inbound;
- (instancetype)initWithHost:(UNBTPHost *)host peerID:(NSString *)peerID handle:(int)handle;
- (int)writeData:(NSData *)data timeout:(int)timeoutMS;
- (void)closeTransport;
@end

// UNBTPCentralLink is the local end of an outgoing connection.
@interface UNBTPCentralLink : UNBTPLink <CBPeripheralDelegate>
@property(nonatomic, strong) UNBTPPeer *peer;
@property(nonatomic, strong) CBCharacteristic *uplink;
@property(nonatomic, strong) CBCharacteristic *downlink;
@property(nonatomic, strong) CBCharacteristic *control;
@property(nonatomic, assign) BOOL ready;
@property(nonatomic, assign) BOOL canSend;
- (instancetype)initWithHost:(UNBTPHost *)host peer:(UNBTPPeer *)peer handle:(int)handle;
- (int)openWithTimeout:(int)timeoutMS;
- (void)connected;
- (void)disconnected;
@end

// UNBTPPeripheralLink is the local end of an incoming connection.
@interface UNBTPPeripheralLink : UNBTPLink
@property(nonatomic, strong) CBCentral *central;
@property(nonatomic, assign) BOOL subscribed;
@property(nonatomic, assign) BOOL accepted;
@property(nonatomic, assign) int reported;
@property(nonatomic, assign) BOOL reportedKnown;
- (instancetype)initWithHost:(UNBTPHost *)host central:(CBCentral *)central peerID:(NSString *)peerID
                      handle:(int)handle;
- (void)subscribedNow;
- (void)controlValue:(NSData *)value;
@end

// UNBTPHost owns the managers, the serial queue and the queues between the
// framework and Go.
@interface UNBTPHost : NSObject <CBCentralManagerDelegate, CBPeripheralManagerDelegate, CBPeripheralDelegate>
@property(nonatomic, readonly) NSCondition *cond;
@property(nonatomic, readonly) CBCentralManager *central;
@property(nonatomic, readonly) CBPeripheralManager *peripheral;
@property(nonatomic, readonly) CBMutableCharacteristic *downlink;
@property(nonatomic, assign) BOOL canNotify;
@property(nonatomic, readonly) dispatch_queue_t queue;
- (BOOL)sessionOpen;
- (void)snapshotCentral:(int *)central peripheral:(int *)peripheral;
- (void)run:(dispatch_block_t)block;
- (int)linkStatus:(UNBTPLink *)link;
- (void)failLink:(UNBTPLink *)link lost:(BOOL)lost;
- (void)enqueue:(NSData *)data link:(UNBTPLink *)link;
- (void)detachLink:(UNBTPLink *)link;
- (void)linkReady:(UNBTPPeripheralLink *)link;
- (void)publishService;
- (void)startAdvertising;
- (void)startScan;
- (void)stopScan;
- (int)openWithMetadata:(NSData *)metadata advertise:(BOOL)advertise timeout:(int)timeoutMS;
- (void)closeSession;
- (void)setMetadata:(NSData *)metadata;
- (int)nextCandidate:(char *)id
                  cap:(int)idCap
             metadata:(void *)metadata
             metaCap:(int)metaCap
               length:(int *)length
              timeout:(int)timeoutMS;
- (int)connectPeer:(NSString *)peerID
           timeout:(int)timeoutMS
            handle:(int *)handle
               mtu:(int *)mtu;
- (int)acceptTimeout:(int)timeoutMS
                  id:(char *)id
                 cap:(int)idCap
              handle:(int *)handle
                 mtu:(int *)mtu;
- (int)readLink:(int)handle into:(void *)buf cap:(int)cap timeout:(int)timeoutMS;
- (int)writeLink:(int)handle data:(NSData *)data timeout:(int)timeoutMS;
- (void)closeLink:(int)handle;
@end

@implementation UNBTPLink

- (instancetype)initWithHost:(UNBTPHost *)host peerID:(NSString *)peerID handle:(int)handle {
  self = [super init];
  if (self == nil) {
    return nil;
  }
  _host = host;
  _peerID = [peerID copy];
  _handle = handle;
  _inbound = [NSMutableArray array];
  return self;
}

- (int)writeData:(NSData *)data timeout:(int)timeoutMS {
  (void)data;
  (void)timeoutMS;
  return UNBTP_ERR_CLOSED;
}

- (void)closeTransport {
}

@end

@implementation UNBTPCentralLink

- (instancetype)initWithHost:(UNBTPHost *)host peer:(UNBTPPeer *)peer handle:(int)handle {
  self = [super initWithHost:host peerID:peer.peerID handle:handle];
  if (self == nil) {
    return nil;
  }
  _peer = peer;
  _canSend = YES;
  return self;
}

- (int)openWithTimeout:(int)timeoutMS {
  UNBTPHost *host = self.host;
  [host run:^{
    [host.cond lock];
    BOOL closed = self.closed;
    [host.cond unlock];
    if (closed) {
      return;
    }
    self.peer.peripheral.delegate = self;
    if (self.peer.peripheral.state == CBPeripheralStateConnected) {
      [self connected];
      return;
    }
    [host.central connectPeripheral:self.peer.peripheral options:nil];
  }];

  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeoutMS / 1000.0];
  [host.cond lock];
  while (!self.ready && !self.closed) {
    if (![host.cond waitUntilDate:deadline]) {
      [host.cond unlock];
      return UNBTP_ERR_TIMEOUT;
    }
  }
  BOOL failed = self.closed;
  int status = self.lost ? UNBTP_ERR_LINK : UNBTP_ERR_CLOSED;
  [host.cond unlock];
  return failed ? status : UNBTP_OK;
}

// connected starts the service discovery of a ready connection.
- (void)connected {
  [self.peer.peripheral discoverServices:@[ [CBUUID UUIDWithString:UNBTPServiceUUID] ]];
}

// disconnected reports a connection the peer or the adapter lost.
- (void)disconnected {
  [self.host failLink:self lost:YES];
}

// readyNow releases the waiting connect call.
- (void)readyNow {
  UNBTPHost *host = self.host;
  [host.cond lock];
  self.ready = YES;
  [host.cond broadcast];
  [host.cond unlock];
}

// sendMTUReport writes the negotiated ATT payload to the control
// characteristic. The peripheral cannot read the ATT MTU, so it adopts the
// value the central reports.
- (void)sendMTUReport {
  int maxWrite = (int)[self.peer.peripheral
      maximumWriteValueLengthForType:CBCharacteristicWriteWithoutResponse];
  int payload = maxWrite >= UNBTPMinPayload ? maxWrite : UNBTPMinPayload;
  if (payload > UNBTPMaxPayload) {
    payload = UNBTPMaxPayload;
  }
  if (self.control == nil) {
    [self.host failLink:self lost:YES];
    return;
  }
  uint8_t report[3] = {
      UNBTPControlMTUReport,
      (uint8_t)(payload >> 8),
      (uint8_t)(payload & 0xff),
  };
  self.mtu = payload;
  [self.peer.peripheral writeValue:[NSData dataWithBytes:report length:sizeof(report)]
                forCharacteristic:self.control
                             type:CBCharacteristicWriteWithResponse];
}

- (int)writeData:(NSData *)data timeout:(int)timeoutMS {
  UNBTPHost *host = self.host;
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeoutMS / 1000.0];
  for (;;) {
    __block BOOL sent = NO;
    __block BOOL closed = NO;
    [host run:^{
      [host.cond lock];
      if (self.closed) {
        closed = YES;
        [host.cond unlock];
        return;
      }
      if (self.canSend && self.peer.peripheral.canSendWriteWithoutResponse && self.uplink != nil) {
        [self.peer.peripheral writeValue:data
                      forCharacteristic:self.uplink
                                   type:CBCharacteristicWriteWithoutResponse];
        sent = YES;
      } else {
        self.canSend = NO;
      }
      [host.cond unlock];
    }];
    if (sent) {
      return UNBTP_OK;
    }
    if (closed) {
      return [host linkStatus:self];
    }

    [host.cond lock];
    while (!self.closed && !self.canSend) {
      if (![host.cond waitUntilDate:deadline]) {
        [host.cond unlock];
        return UNBTP_ERR_TIMEOUT;
      }
    }
    BOOL stopped = self.closed;
    int status = [host linkStatus:self];
    [host.cond unlock];
    if (stopped) {
      return status;
    }
  }
}

- (void)closeTransport {
  [self.peer.peripheral setDelegate:nil];
  if (self.peer.peripheral.state != CBPeripheralStateDisconnected) {
    [self.host.central cancelPeripheralConnection:self.peer.peripheral];
  }
}

#pragma mark - CBPeripheralDelegate

- (void)peripheralIsReadyToSendWriteWithoutResponse:(CBPeripheral *)peripheral {
  (void)peripheral;
  UNBTPHost *host = self.host;
  [host.cond lock];
  self.canSend = YES;
  [host.cond broadcast];
  [host.cond unlock];
}

- (void)peripheral:(CBPeripheral *)peripheral didDiscoverServices:(NSError *)error {
  if (error != nil) {
    [self.host failLink:self lost:YES];
    return;
  }
  for (CBService *service in peripheral.services) {
    if ([service.UUID isEqual:[CBUUID UUIDWithString:UNBTPServiceUUID]]) {
      [peripheral discoverCharacteristics:nil forService:service];
      return;
    }
  }
  [self.host failLink:self lost:YES];
}

- (void)peripheral:(CBPeripheral *)peripheral
    didDiscoverCharacteristicsForService:(CBService *)service
                                   error:(NSError *)error {
  if (error != nil) {
    [self.host failLink:self lost:YES];
    return;
  }
  for (CBCharacteristic *characteristic in service.characteristics) {
    if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPUplinkUUID]]) {
      self.uplink = characteristic;
    } else if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPDownlinkUUID]]) {
      self.downlink = characteristic;
    } else if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPControlUUID]]) {
      self.control = characteristic;
    }
  }
  if (self.uplink == nil || self.downlink == nil || self.control == nil) {
    [self.host failLink:self lost:YES];
    return;
  }
  [peripheral setNotifyValue:YES forCharacteristic:self.downlink];
}

- (void)peripheral:(CBPeripheral *)peripheral
    didUpdateNotificationStateForCharacteristic:(CBCharacteristic *)characteristic
                                          error:(NSError *)error {
  if (error != nil || !characteristic.isNotifying) {
    [self.host failLink:self lost:YES];
    return;
  }
  if (![characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPDownlinkUUID]]) {
    return;
  }
  [self sendMTUReport];
}

- (void)peripheral:(CBPeripheral *)peripheral
    didWriteValueForCharacteristic:(CBCharacteristic *)characteristic
                             error:(NSError *)error {
  if (![characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPControlUUID]]) {
    return;
  }
  if (error != nil) {
    [self.host failLink:self lost:YES];
    return;
  }
  [self readyNow];
}

- (void)peripheral:(CBPeripheral *)peripheral
    didUpdateValueForCharacteristic:(CBCharacteristic *)characteristic
                              error:(NSError *)error {
  if (error != nil || characteristic.value.length == 0) {
    return;
  }
  if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPDownlinkUUID]]) {
    [self.host enqueue:characteristic.value link:self];
  }
}

@end

@implementation UNBTPPeripheralLink

- (instancetype)initWithHost:(UNBTPHost *)host
                     central:(CBCentral *)central
                      peerID:(NSString *)peerID
                      handle:(int)handle {
  self = [super initWithHost:host peerID:peerID handle:handle];
  if (self == nil) {
    return nil;
  }
  _central = central;
  self.mtu = UNBTPMinPayload;
  return self;
}

// subscribedNow marks the downlink subscription and fails the link when the
// central does not report an ATT payload in time.
- (void)subscribedNow {
  UNBTPHost *host = self.host;
  [host.cond lock];
  self.subscribed = YES;
  [host.cond broadcast];
  [host.cond unlock];
  [host linkReady:self];

  __weak UNBTPPeripheralLink *weakSelf = self;
  dispatch_after(
      dispatch_time(DISPATCH_TIME_NOW, (int64_t)(UNBTPMTUTimeout * NSEC_PER_SEC)), host.queue,
      ^{
        UNBTPPeripheralLink *link = weakSelf;
        if (link == nil) {
          return;
        }
        [host.cond lock];
        BOOL ready = link.reportedKnown && link.subscribed;
        BOOL closed = link.closed;
        [host.cond unlock];
        if (!ready && !closed) {
          [host failLink:link lost:YES];
        }
      });
}

// controlValue adopts the ATT payload the central reported. CoreBluetooth does
// not expose the ATT MTU on the peripheral side, so the central report is the
// only measurement.
- (void)controlValue:(NSData *)value {
  if (value.length != 3) {
    return;
  }
  const uint8_t *bytes = value.bytes;
  if (bytes[0] != UNBTPControlMTUReport) {
    return;
  }
  int payload = ((int)bytes[1] << 8) | (int)bytes[2];
  if (payload < UNBTPMinPayload || payload > UNBTPMaxPayload) {
    return;
  }
  UNBTPHost *host = self.host;
  [host.cond lock];
  self.reported = payload;
  self.reportedKnown = YES;
  [host.cond unlock];
  [host linkReady:self];
}

- (int)writeData:(NSData *)data timeout:(int)timeoutMS {
  UNBTPHost *host = self.host;
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeoutMS / 1000.0];
  for (;;) {
    __block BOOL sent = NO;
    __block BOOL closed = NO;
    [host run:^{
      [host.cond lock];
      if (self.closed) {
        closed = YES;
        [host.cond unlock];
        return;
      }
      BOOL accepted = [host.peripheral updateValue:data
                                 forCharacteristic:host.downlink
                              onSubscribedCentrals:@[ self.central ]];
      if (!accepted) {
        host.canNotify = NO;
      }
      sent = accepted;
      [host.cond unlock];
    }];
    if (sent) {
      return UNBTP_OK;
    }
    if (closed) {
      return [host linkStatus:self];
    }

    [host.cond lock];
    while (!self.closed && !host.canNotify) {
      if (![host.cond waitUntilDate:deadline]) {
        [host.cond unlock];
        return UNBTP_ERR_TIMEOUT;
      }
    }
    BOOL stopped = self.closed;
    int status = [host linkStatus:self];
    [host.cond unlock];
    if (stopped) {
      return status;
    }
  }
}

@end

@implementation UNBTPHost {
  dispatch_queue_t _queue;
  NSCondition *_cond;
  CBCentralManager *_central;
  CBPeripheralManager *_peripheral;
  CBMutableCharacteristic *_metadata;
  CBMutableCharacteristic *_uplink;
  CBMutableCharacteristic *_downlink;
  CBMutableCharacteristic *_control;

  // Queue-only state.
  BOOL _serviceAdded;
  BOOL _serviceAdding;
  BOOL _scanned;
  BOOL _advertise;

  // State guarded by _cond.
  int _centralState;
  int _peripheralState;
  BOOL _opened;
  BOOL _closed;
  BOOL _canNotify;
  NSData *_metadataValue;
  NSMutableArray<UNBTPPeer *> *_peers;
  NSMutableDictionary<NSString *, UNBTPPeer *> *_peerByUUID;
  NSMutableDictionary<NSString *, UNBTPPeer *> *_peerByID;
  NSMutableDictionary<NSString *, UNBTPCentralLink *> *_centralLinks;
  NSMutableDictionary<NSString *, UNBTPCentralLink *> *_centralLinkByUUID;
  NSMutableDictionary<NSString *, UNBTPPeripheralLink *> *_peripheralLinks;
  NSMutableArray<UNBTPPeripheralLink *> *_accepted;
  NSMutableArray<NSDictionary *> *_candidates;
  NSMutableSet<NSString *> *_burst;
  NSMutableDictionary<NSNumber *, UNBTPLink *> *_links;
  int _reading;
  int _nextPeer;
  int _nextLink;
}

- (instancetype)init {
  self = [super init];
  if (self == nil) {
    return nil;
  }
  _queue = dispatch_queue_create("app.unison.bluetooth", DISPATCH_QUEUE_SERIAL);
  dispatch_queue_set_specific(_queue, &UNBTPQueueKey, (__bridge void *)self, NULL);
  _cond = [[NSCondition alloc] init];
  _peers = [NSMutableArray array];
  _peerByUUID = [NSMutableDictionary dictionary];
  _peerByID = [NSMutableDictionary dictionary];
  _centralLinks = [NSMutableDictionary dictionary];
  _centralLinkByUUID = [NSMutableDictionary dictionary];
  _peripheralLinks = [NSMutableDictionary dictionary];
  _accepted = [NSMutableArray array];
  _candidates = [NSMutableArray array];
  _burst = [NSMutableSet set];
  _links = [NSMutableDictionary dictionary];
  _metadataValue = [NSData data];
  _canNotify = YES;
  _centralState = UNBTP_STATE_UNKNOWN;
  _peripheralState = UNBTP_STATE_UNKNOWN;
  _central = [[CBCentralManager alloc] initWithDelegate:self queue:_queue];
  _peripheral = [[CBPeripheralManager alloc] initWithDelegate:self queue:_queue];
  return self;
}

- (NSCondition *)cond {
  return _cond;
}

- (CBCentralManager *)central {
  return _central;
}

- (CBPeripheralManager *)peripheral {
  return _peripheral;
}

- (CBMutableCharacteristic *)downlink {
  return _downlink;
}

- (dispatch_queue_t)queue {
  return _queue;
}

// sessionOpen reports whether a session can take calls.
- (BOOL)sessionOpen {
  [_cond lock];
  BOOL open = _opened && !_closed;
  [_cond unlock];
  return open;
}

// snapshotCentral returns the manager states after the first resolution.
- (void)snapshotCentral:(int *)central peripheral:(int *)peripheral {
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:0.3];
  [_cond lock];
  while ((central != NULL && _centralState == UNBTP_STATE_UNKNOWN) ||
         (peripheral != NULL && _peripheralState == UNBTP_STATE_UNKNOWN)) {
    if (![_cond waitUntilDate:deadline]) {
      break;
    }
  }
  if (central != NULL) {
    *central = _centralState;
  }
  if (peripheral != NULL) {
    *peripheral = _peripheralState;
  }
  [_cond unlock];
}

// run executes a block on the serial queue and never deadlocks from a callback.
- (void)run:(dispatch_block_t)block {
  if (dispatch_get_specific(&UNBTPQueueKey) == (__bridge void *)self) {
    block();
    return;
  }
  dispatch_sync(_queue, block);
}

// linkStatus returns the error of a stopped link. The caller holds the lock.
- (int)linkStatus:(UNBTPLink *)link {
  return link.lost ? UNBTP_ERR_LINK : UNBTP_ERR_CLOSED;
}

// failLink stops a link and releases the transport.
- (void)failLink:(UNBTPLink *)link lost:(BOOL)lost {
  [self detachLink:link];
  [_cond lock];
  if (!link.closed) {
    link.closed = YES;
    link.lost = lost;
    [link.inbound removeAllObjects];
  }
  [_cond broadcast];
  [_cond unlock];
  [self run:^{
    [link closeTransport];
  }];
}

// enqueue appends one fragment to the bounded queue of a link.
- (void)enqueue:(NSData *)data link:(UNBTPLink *)link {
  if (data.length == 0) {
    return;
  }
  BOOL overflow = NO;
  [_cond lock];
  if (!link.closed) {
    if (link.inbound.count < (NSUInteger)UNBTPInboundLimit) {
      [link.inbound addObject:[data copy]];
    } else {
      link.closed = YES;
      link.lost = YES;
      [link.inbound removeAllObjects];
      overflow = YES;
    }
    [_cond broadcast];
  }
  [_cond unlock];
  if (overflow) {
    [self run:^{
      [link closeTransport];
    }];
  }
}

// detachLink removes a link from the registries of the session. It does not
// release the handle, so the reader still reports the failure.
- (void)detachLink:(UNBTPLink *)link {
  [_cond lock];
  if ([link isKindOfClass:[UNBTPCentralLink class]]) {
    UNBTPCentralLink *central = (UNBTPCentralLink *)link;
    NSString *key = central.peer.peripheral.identifier.UUIDString;
    if (key != nil) {
      [_centralLinkByUUID removeObjectForKey:key];
    }
    [_centralLinks removeObjectForKey:link.peerID];
  } else if ([link isKindOfClass:[UNBTPPeripheralLink class]]) {
    UNBTPPeripheralLink *peripheral = (UNBTPPeripheralLink *)link;
    NSString *key = peripheral.central.identifier.UUIDString;
    if (key != nil) {
      [_peripheralLinks removeObjectForKey:key];
    }
  }
  [_accepted removeObjectIdenticalTo:(id)link];
  [_cond broadcast];
  [_cond unlock];
}

// peerLocked returns the peer of one hardware identifier. The caller holds the
// lock.
- (UNBTPPeer *)peerLocked:(NSUUID *)identifier peripheral:(CBPeripheral *)peripheral {
  NSString *key = identifier.UUIDString;
  UNBTPPeer *peer = _peerByUUID[key];
  if (peer != nil) {
    if (peripheral != nil) {
      peer.peripheral = peripheral;
    }
    return peer;
  }
  peer = [[UNBTPPeer alloc] init];
  peer.peerID = [NSString stringWithFormat:@"peer-%d", ++_nextPeer];
  peer.peripheral = peripheral;
  _peerByUUID[key] = peer;
  _peerByID[peer.peerID] = peer;
  [_peers addObject:peer];
  return peer;
}

// peripheralLinkLocked returns the inbound link of one central. The caller
// holds the lock.
- (UNBTPPeripheralLink *)peripheralLinkLocked:(CBCentral *)central create:(BOOL)create {
  // A callback of a stopped session must not create a link that a later
  // session would inherit.
  if (create && !(_opened && !_closed)) {
    return nil;
  }
  NSString *key = central.identifier.UUIDString;
  UNBTPPeripheralLink *link = _peripheralLinks[key];
  if (link != nil || !create) {
    return link;
  }
  if (_peripheralLinks.count >= (NSUInteger)UNBTPPeerLimit) {
    return nil;
  }
  UNBTPPeer *peer = [self peerLocked:central.identifier peripheral:nil];
  link = [[UNBTPPeripheralLink alloc] initWithHost:self
                                           central:central
                                            peerID:peer.peerID
                                            handle:++_nextLink];
  _peripheralLinks[key] = link;
  _links[@(link.handle)] = link;
  return link;
}

// linkReady accepts an inbound link once it has a subscription and the ATT
// payload the central reported. The two ends must use the same payload, so a
// link without a report is closed by the timer of subscribedNow instead of
// running at a different size.
- (void)linkReady:(UNBTPPeripheralLink *)link {
  BOOL rejected = NO;
  [_cond lock];
  if (link.closed || link.accepted) {
    [_cond unlock];
    return;
  }
  if (!link.reportedKnown || !link.subscribed) {
    [_cond unlock];
    return;
  }
  link.mtu = link.reported;
  if (_accepted.count < (NSUInteger)UNBTPPeerLimit) {
    link.accepted = YES;
    [_accepted addObject:link];
    [_cond broadcast];
  } else {
    // The Go side never receives the handle of a rejected link, so no reader
    // can close it later. Drop the handle and detach the link here.
    [_links removeObjectForKey:@(link.handle)];
    rejected = YES;
  }
  [_cond unlock];
  if (rejected) {
    [self failLink:link lost:YES];
  }
}

#pragma mark - Session

- (int)openWithMetadata:(NSData *)metadata advertise:(BOOL)advertise timeout:(int)timeoutMS {
  [_cond lock];
  if (_opened) {
    [_cond unlock];
    return UNBTP_ERR_BUSY;
  }
  _opened = YES;
  _closed = NO;
  _metadataValue = metadata.length > 0 ? [metadata copy] : [NSData data];
  [_cond broadcast];
  [_cond unlock];

  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeoutMS / 1000.0];
  int status = UNBTP_ERR_TIMEOUT;
  [_cond lock];
  for (;;) {
    if (!_opened || _closed) {
      status = UNBTP_ERR_CLOSED;
      break;
    }
    int central = _centralState;
    int peripheral = _peripheralState;
    if (central == UNBTP_STATE_UNSUPPORTED || peripheral == UNBTP_STATE_UNSUPPORTED) {
      status = UNBTP_ERR_UNSUPPORTED;
      break;
    }
    if (central == UNBTP_STATE_UNAUTHORIZED || peripheral == UNBTP_STATE_UNAUTHORIZED) {
      status = UNBTP_ERR_PERMISSION;
      break;
    }
    if (central == UNBTP_STATE_OFF || peripheral == UNBTP_STATE_OFF) {
      status = UNBTP_ERR_OFF;
      break;
    }
    if (central == UNBTP_STATE_ON && peripheral == UNBTP_STATE_ON) {
      status = UNBTP_OK;
      break;
    }
    if (![_cond waitUntilDate:deadline]) {
      break;
    }
  }
  [_cond unlock];

  if (status != UNBTP_OK) {
    [self closeSession];
    return status;
  }
  [self run:^{
    [_cond lock];
    BOOL open = _opened && !_closed;
    [_cond unlock];
    if (!open) {
      return;
    }
    _advertise = advertise;
    [self publishService];
    if (advertise) {
      [self startAdvertising];
    }
  }];
  return UNBTP_OK;
}

- (void)closeSession {
  [_cond lock];
  if (!_opened && _closed) {
    [_cond unlock];
    return;
  }
  _opened = NO;
  _closed = YES;
  for (UNBTPLink *link in _links.allValues) {
    link.closed = YES;
    link.lost = NO;
    [link.inbound removeAllObjects];
  }
  NSArray<UNBTPLink *> *links = _links.allValues;
  [_centralLinks removeAllObjects];
  [_centralLinkByUUID removeAllObjects];
  [_peripheralLinks removeAllObjects];
  [_accepted removeAllObjects];
  [_candidates removeAllObjects];
  [_burst removeAllObjects];
  [_links removeAllObjects];
  for (UNBTPPeer *peer in _peers) {
    peer.reading = NO;
    peer.pendingMetadata = nil;
  }
  _reading = 0;
  _canNotify = YES;
  _metadataValue = [NSData data];
  [_cond broadcast];
  [_cond unlock];

  [self run:^{
    _scanned = NO;
    _advertise = NO;
    [_central stopScan];
    [_peripheral stopAdvertising];
    [_peripheral removeAllServices];
    _serviceAdded = NO;
    _serviceAdding = NO;
    _metadata = nil;
    _uplink = nil;
    _downlink = nil;
    _control = nil;
    for (UNBTPLink *link in links) {
      [link closeTransport];
    }
    for (UNBTPPeer *peer in _peers) {
      if (peer.peripheral != nil && peer.peripheral.state != CBPeripheralStateDisconnected) {
        [_central cancelPeripheralConnection:peer.peripheral];
      }
    }
  }];
}

- (void)setMetadata:(NSData *)metadata {
  NSData *value = [NSData data];
  if (metadata.length > 0) {
    NSUInteger length = MIN((NSUInteger)UNBTPMaxMetadata, metadata.length);
    value = [metadata subdataWithRange:NSMakeRange(0, length)];
  }
  [_cond lock];
  _metadataValue = value;
  BOOL open = _opened && !_closed;
  [_cond broadcast];
  [_cond unlock];
  if (!open) {
    return;
  }
  [self run:^{
    if (_metadata == nil) {
      return;
    }
    [_peripheral updateValue:value forCharacteristic:_metadata onSubscribedCentrals:nil];
  }];
}

#pragma mark - Discovery

- (void)startScan {
  [_cond lock];
  BOOL open = _opened && !_closed;
  int state = _centralState;
  [_cond unlock];
  if (!open || state != UNBTP_STATE_ON || _scanned) {
    return;
  }
  _scanned = YES;
  [_cond lock];
  [_burst removeAllObjects];
  [_candidates removeAllObjects];
  [_cond unlock];
  [_central scanForPeripheralsWithServices:@[ [CBUUID UUIDWithString:UNBTPServiceUUID] ]
                                   options:@{CBCentralManagerScanOptionAllowDuplicatesKey : @NO}];
}

- (void)stopScan {
  _scanned = NO;
  [_central stopScan];
}

- (int)nextCandidate:(char *)id
                  cap:(int)idCap
             metadata:(void *)metadata
             metaCap:(int)metaCap
               length:(int *)length
              timeout:(int)timeoutMS {
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeoutMS / 1000.0];
  [_cond lock];
  for (;;) {
    if (!_opened || _closed) {
      [_cond unlock];
      return UNBTP_ERR_CLOSED;
    }
    if (_candidates.count > 0) {
      NSDictionary *entry = _candidates.firstObject;
      [_candidates removeObjectAtIndex:0];
      NSString *peerID = entry[@"id"];
      NSData *data = entry[@"metadata"];
      UNBTPCopyString(peerID, id, idCap);
      NSUInteger copied = MIN((NSUInteger)metaCap, data.length);
      if (copied > 0) {
        memcpy(metadata, data.bytes, copied);
      }
      if (length != NULL) {
        *length = (int)copied;
      }
      [_cond unlock];
      return UNBTP_OK;
    }
    if (![_cond waitUntilDate:deadline]) {
      [_cond unlock];
      return UNBTP_ERR_TIMEOUT;
    }
  }
}

// finishRead completes a metadata read and offers the candidate in a burst.
// The probe connection stays open briefly so Connect can adopt it without
// triggering a disconnect and BLE address rotation on the peripheral.
- (void)finishRead:(UNBTPPeer *)peer generation:(NSUInteger)generation metadata:(NSData *)metadata {
  BOOL cancelNow = YES;
  [_cond lock];
  if (!peer.reading || peer.generation != generation) {
    [_cond unlock];
    return;
  }
  peer.reading = NO;
  if (_reading > 0) {
    _reading--;
  }
  BOOL open = _opened && !_closed;
  if (metadata != nil && open) {
    peer.metadata = metadata;
    if (_scanned && _centralLinkByUUID[peer.peripheral.identifier.UUIDString] == nil &&
        ![_burst containsObject:peer.peerID] &&
        _candidates.count < (NSUInteger)UNBTPCandidateLimit) {
      [_burst addObject:peer.peerID];
      [_candidates addObject:@{@"id" : peer.peerID, @"metadata" : metadata}];
      [_cond broadcast];
      cancelNow = NO;
    }
  }
  peer.pendingMetadata = nil;
  [_cond unlock];
  if (cancelNow) {
    [_central cancelPeripheralConnection:peer.peripheral];
    return;
  }
  __weak UNBTPHost *weakSelf = self;
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW,
                               (int64_t)(UNBTPMetadataTimeout * NSEC_PER_SEC)),
                 _queue, ^{
                   [weakSelf expireProbe:peer generation:generation];
                 });
}

// expireProbe closes a probe connection that Connect did not adopt in time.
- (void)expireProbe:(UNBTPPeer *)peer generation:(NSUInteger)generation {
  BOOL shouldCancel = NO;
  [_cond lock];
  if (peer.generation == generation && !peer.reading &&
      _centralLinkByUUID[peer.peripheral.identifier.UUIDString] == nil &&
      peer.peripheral != nil &&
      peer.peripheral.state != CBPeripheralStateDisconnected) {
    shouldCancel = YES;
  }
  [_cond unlock];
  if (shouldCancel) {
    [_central cancelPeripheralConnection:peer.peripheral];
  }
}

- (void)beginRead:(UNBTPPeer *)peer {
  NSUInteger generation = peer.generation;
  peer.peripheral.delegate = self;
  __weak UNBTPHost *weakSelf = self;
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW,
                               (int64_t)(UNBTPMetadataTimeout * NSEC_PER_SEC)),
                 _queue, ^{
                   [weakSelf finishRead:peer generation:generation metadata:nil];
                 });
  [_central connectPeripheral:peer.peripheral options:nil];
}

- (void)centralManager:(CBCentralManager *)central
    didDiscoverPeripheral:(CBPeripheral *)peripheral
        advertisementData:(NSDictionary<NSString *, id> *)advertisementData
                     RSSI:(NSNumber *)RSSI {
  (void)central;
  (void)RSSI;
  if (!_scanned) {
    return;
  }
  NSArray<CBUUID *> *services = advertisementData[CBAdvertisementDataServiceUUIDsKey];
  if (![services containsObject:[CBUUID UUIDWithString:UNBTPServiceUUID]]) {
    return;
  }

  BOOL begin = NO;
  [_cond lock];
  UNBTPPeer *peer = [self peerLocked:peripheral.identifier peripheral:peripheral];
  NSTimeInterval now = [NSDate timeIntervalSinceReferenceDate];
  if (_centralLinkByUUID[peripheral.identifier.UUIDString] == nil && !peer.reading &&
      ![_burst containsObject:peer.peerID] && peer.peripheral != nil) {
    if (_reading < UNBTPReadLimit && (now - peer.lastRead) >= UNBTPMetadataRate) {
      peer.reading = YES;
      peer.lastRead = now;
      peer.generation++;
      _reading++;
      begin = YES;
    } else if (peer.metadata != nil &&
               _candidates.count < (NSUInteger)UNBTPCandidateLimit) {
      [_burst addObject:peer.peerID];
      [_candidates addObject:@{@"id" : peer.peerID, @"metadata" : peer.metadata}];
      [_cond broadcast];
    }
  }
  [_cond unlock];
  if (!begin) {
    return;
  }
  [self beginRead:peer];
}

- (void)centralManager:(CBCentralManager *)central didConnectPeripheral:(CBPeripheral *)peripheral {
  (void)central;
  UNBTPCentralLink *link = nil;
  UNBTPPeer *peer = nil;
  BOOL reading = NO;
  [_cond lock];
  link = _centralLinkByUUID[peripheral.identifier.UUIDString];
  peer = _peerByUUID[peripheral.identifier.UUIDString];
  reading = peer.reading;
  [_cond unlock];

  if (link != nil) {
    [link connected];
    return;
  }
  if (peer != nil && reading) {
    peripheral.delegate = self;
    [peripheral discoverServices:@[ [CBUUID UUIDWithString:UNBTPServiceUUID] ]];
    return;
  }
  [_central cancelPeripheralConnection:peripheral];
}

- (void)centralManager:(CBCentralManager *)central
    didFailToConnectPeripheral:(CBPeripheral *)peripheral
                         error:(NSError *)error {
  (void)central;
  (void)error;
  [self connectionLost:peripheral];
}

- (void)centralManager:(CBCentralManager *)central
    didDisconnectPeripheral:(CBPeripheral *)peripheral
                      error:(NSError *)error {
  (void)central;
  (void)error;
  [self connectionLost:peripheral];
}

// connectionLost fails the link or the metadata read of one peripheral.
- (void)connectionLost:(CBPeripheral *)peripheral {
  UNBTPCentralLink *link = nil;
  UNBTPPeer *peer = nil;
  NSUInteger generation = 0;
  BOOL reading = NO;
  [_cond lock];
  link = _centralLinkByUUID[peripheral.identifier.UUIDString];
  peer = _peerByUUID[peripheral.identifier.UUIDString];
  if (peer != nil) {
    reading = peer.reading;
    generation = peer.generation;
    NSData *metadata = peer.pendingMetadata;
    peer.pendingMetadata = nil;
    if (link == nil && metadata != nil && _opened && !_closed && _scanned &&
        ![_burst containsObject:peer.peerID]) {
      [_burst addObject:peer.peerID];
      if (_candidates.count < (NSUInteger)UNBTPCandidateLimit) {
        [_candidates addObject:@{@"id" : peer.peerID, @"metadata" : metadata}];
      }
      [_cond broadcast];
    }
  }
  [_cond unlock];

  if (link != nil) {
    [link disconnected];
  }
  if (peer != nil && reading) {
    [self finishRead:peer generation:generation metadata:nil];
  }
}

- (void)peripheral:(CBPeripheral *)peripheral didDiscoverServices:(NSError *)error {
  if (error != nil) {
    [self connectionLost:peripheral];
    return;
  }
  for (CBService *service in peripheral.services) {
    if ([service.UUID isEqual:[CBUUID UUIDWithString:UNBTPServiceUUID]]) {
      [peripheral discoverCharacteristics:@[ [CBUUID UUIDWithString:UNBTPMetadataUUID] ]
                               forService:service];
      return;
    }
  }
  [self connectionLost:peripheral];
}

- (void)peripheral:(CBPeripheral *)peripheral
    didDiscoverCharacteristicsForService:(CBService *)service
                                   error:(NSError *)error {
  if (error != nil) {
    [self connectionLost:peripheral];
    return;
  }
  for (CBCharacteristic *characteristic in service.characteristics) {
    if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPMetadataUUID]]) {
      [peripheral readValueForCharacteristic:characteristic];
      return;
    }
  }
  [self connectionLost:peripheral];
}

- (void)peripheral:(CBPeripheral *)peripheral
    didUpdateValueForCharacteristic:(CBCharacteristic *)characteristic
                              error:(NSError *)error {
  UNBTPPeer *peer = nil;
  NSUInteger generation = 0;
  BOOL reading = NO;
  [_cond lock];
  peer = _peerByUUID[peripheral.identifier.UUIDString];
  if (peer != nil) {
    reading = peer.reading;
    generation = peer.generation;
  }
  [_cond unlock];
  if (!reading) {
    return;
  }
  NSData *value = error == nil ? characteristic.value : nil;
  [self finishRead:peer generation:generation metadata:value];
}

#pragma mark - Connection

- (int)connectPeer:(NSString *)peerID
           timeout:(int)timeoutMS
            handle:(int *)handle
               mtu:(int *)mtu {
  UNBTPCentralLink *link = nil;
  [_cond lock];
  if (!_opened || _closed) {
    [_cond unlock];
    return UNBTP_ERR_CLOSED;
  }
  UNBTPPeer *peer = _peerByID[peerID];
  if (peer == nil || peer.peripheral == nil) {
    [_cond unlock];
    return UNBTP_ERR_LINK;
  }
  if (_centralLinks[peerID] != nil) {
    [_cond unlock];
    return UNBTP_ERR_BUSY;
  }
  link = [[UNBTPCentralLink alloc] initWithHost:self peer:peer handle:++_nextLink];
  _centralLinks[peerID] = link;
  _centralLinkByUUID[peer.peripheral.identifier.UUIDString] = link;
  _links[@(link.handle)] = link;
  [_cond unlock];

  int status = [link openWithTimeout:timeoutMS];
  if (status != UNBTP_OK) {
    [self detachLink:link];
    [_cond lock];
    link.closed = YES;
    [_links removeObjectForKey:@(link.handle)];
    [_cond unlock];
    [self run:^{
      [link closeTransport];
    }];
    return status;
  }
  if (handle != NULL) {
    *handle = link.handle;
  }
  if (mtu != NULL) {
    *mtu = link.mtu;
  }
  return UNBTP_OK;
}

- (int)acceptTimeout:(int)timeoutMS
                  id:(char *)id
                 cap:(int)idCap
              handle:(int *)handle
                 mtu:(int *)mtu {
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeoutMS / 1000.0];
  [_cond lock];
  for (;;) {
    if (!_opened || _closed) {
      [_cond unlock];
      return UNBTP_ERR_CLOSED;
    }
    while (_accepted.count > 0) {
      UNBTPPeripheralLink *link = _accepted.firstObject;
      [_accepted removeObjectAtIndex:0];
      if (link.closed) {
        continue;
      }
      UNBTPCopyString(link.peerID, id, idCap);
      if (handle != NULL) {
        *handle = link.handle;
      }
      if (mtu != NULL) {
        *mtu = link.mtu;
      }
      [_cond unlock];
      return UNBTP_OK;
    }
    if (![_cond waitUntilDate:deadline]) {
      [_cond unlock];
      return UNBTP_ERR_TIMEOUT;
    }
  }
}

#pragma mark - Links

- (int)readLink:(int)handle into:(void *)buf cap:(int)cap timeout:(int)timeoutMS {
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeoutMS / 1000.0];
  [_cond lock];
  UNBTPLink *link = _links[@(handle)];
  if (link == nil) {
    [_cond unlock];
    return UNBTP_ERR_CLOSED;
  }
  int status = UNBTP_ERR_TIMEOUT;
  for (;;) {
    if (link.inbound.count > 0) {
      NSData *data = link.inbound.firstObject;
      [link.inbound removeObjectAtIndex:0];
      NSUInteger copied = MIN((NSUInteger)cap, data.length);
      if (copied > 0) {
        memcpy(buf, data.bytes, copied);
      }
      status = (int)copied;
      break;
    }
    if (link.closed) {
      status = [self linkStatus:link];
      break;
    }
    if (![_cond waitUntilDate:deadline]) {
      break;
    }
  }
  [_cond unlock];
  return status;
}

- (int)writeLink:(int)handle data:(NSData *)data timeout:(int)timeoutMS {
  [_cond lock];
  UNBTPLink *link = _links[@(handle)];
  [_cond unlock];
  if (link == nil) {
    return UNBTP_ERR_CLOSED;
  }
  return [link writeData:data timeout:timeoutMS];
}

- (void)closeLink:(int)handle {
  [_cond lock];
  UNBTPLink *link = _links[@(handle)];
  if (link == nil) {
    [_cond unlock];
    return;
  }
  [_links removeObjectForKey:@(handle)];
  [_accepted removeObjectIdenticalTo:(id)link];
  if ([link isKindOfClass:[UNBTPCentralLink class]]) {
    UNBTPCentralLink *central = (UNBTPCentralLink *)link;
    [_centralLinks removeObjectForKey:link.peerID];
    NSString *key = central.peer.peripheral.identifier.UUIDString;
    if (key != nil) {
      [_centralLinkByUUID removeObjectForKey:key];
    }
  } else if ([link isKindOfClass:[UNBTPPeripheralLink class]]) {
    UNBTPPeripheralLink *peripheral = (UNBTPPeripheralLink *)link;
    NSString *key = peripheral.central.identifier.UUIDString;
    if (key != nil) {
      [_peripheralLinks removeObjectForKey:key];
    }
  }
  link.closed = YES;
  link.lost = NO;
  [link.inbound removeAllObjects];
  [_cond broadcast];
  [_cond unlock];

  [self run:^{
    [link closeTransport];
  }];
}

#pragma mark - CBCentralManagerDelegate

- (void)centralManagerDidUpdateState:(CBCentralManager *)central {
  (void)central;
  int state = UNBTPStateCode(_central.state);
  NSArray<UNBTPCentralLink *> *links = nil;
  [_cond lock];
  _centralState = state;
  if (state != UNBTP_STATE_ON) {
    links = _centralLinks.allValues;
  }
  [_cond broadcast];
  [_cond unlock];

  if (state == UNBTP_STATE_ON) {
    return;
  }
  _scanned = NO;
  [self run:^{
    [_central stopScan];
  }];
  for (UNBTPCentralLink *link in links) {
    [self failLink:link lost:YES];
  }
}

#pragma mark - CBPeripheralManagerDelegate

- (void)peripheralManagerDidUpdateState:(CBPeripheralManager *)peripheral {
  (void)peripheral;
  int state = UNBTPStateCode(_peripheral.state);
  NSArray<UNBTPPeripheralLink *> *links = nil;
  [_cond lock];
  BOOL open = _opened && !_closed;
  _peripheralState = state;
  if (state != UNBTP_STATE_ON) {
    links = _peripheralLinks.allValues;
  }
  [_cond broadcast];
  [_cond unlock];

  if (!open) {
    return;
  }
  if (state == UNBTP_STATE_ON) {
    [self run:^{
      [self publishService];
      if (_advertise) {
        [self startAdvertising];
      }
    }];
    return;
  }
  [self run:^{
    _serviceAdded = NO;
    _serviceAdding = NO;
    [_peripheral stopAdvertising];
    _metadata = nil;
    _uplink = nil;
    _downlink = nil;
    _control = nil;
  }];
  for (UNBTPPeripheralLink *link in links) {
    [self failLink:link lost:YES];
  }
}

// publishService adds the GATT service of the bearer to the peripheral.
- (void)publishService {
  if (_serviceAdded || _serviceAdding || _peripheral.state != CBManagerStatePoweredOn) {
    return;
  }
  _metadata = [[CBMutableCharacteristic alloc]
      initWithType:[CBUUID UUIDWithString:UNBTPMetadataUUID]
        properties:(CBCharacteristicPropertyRead | CBCharacteristicPropertyIndicate)
             value:nil
       permissions:CBAttributePermissionsReadable];
  _uplink = [[CBMutableCharacteristic alloc]
      initWithType:[CBUUID UUIDWithString:UNBTPUplinkUUID]
        properties:(CBCharacteristicPropertyWrite | CBCharacteristicPropertyWriteWithoutResponse)
             value:nil
       permissions:CBAttributePermissionsWriteable];
  _downlink = [[CBMutableCharacteristic alloc]
      initWithType:[CBUUID UUIDWithString:UNBTPDownlinkUUID]
        properties:CBCharacteristicPropertyNotify
             value:nil
       permissions:0];
  _control = [[CBMutableCharacteristic alloc]
      initWithType:[CBUUID UUIDWithString:UNBTPControlUUID]
        properties:(CBCharacteristicPropertyWrite | CBCharacteristicPropertyIndicate)
             value:nil
       permissions:CBAttributePermissionsWriteable];

  CBMutableService *service = [[CBMutableService alloc]
      initWithType:[CBUUID UUIDWithString:UNBTPServiceUUID]
            primary:YES];
  service.characteristics = @[ _metadata, _uplink, _downlink, _control ];
  _serviceAdding = YES;
  [_peripheral addService:service];
}

// startAdvertising advertises the service UUID. Nothing else is advertised.
- (void)startAdvertising {
  if (!_advertise || !_serviceAdded || _peripheral.state != CBManagerStatePoweredOn) {
    return;
  }
  [_peripheral startAdvertising:@{
    CBAdvertisementDataServiceUUIDsKey : @[ [CBUUID UUIDWithString:UNBTPServiceUUID] ]
  }];
}

- (void)peripheralManager:(CBPeripheralManager *)peripheral
            didAddService:(CBService *)service
                    error:(NSError *)error {
  (void)peripheral;
  (void)service;
  _serviceAdding = NO;
  _serviceAdded = error == nil;
  if (!_serviceAdded) {
    return;
  }
  if (_advertise) {
    [self startAdvertising];
  }
}

- (void)peripheralManagerDidStartAdvertising:(CBPeripheralManager *)peripheral
                                       error:(NSError *)error {
  (void)peripheral;
  (void)error;
}

- (void)peripheralManager:(CBPeripheralManager *)peripheral
    didReceiveReadRequest:(CBATTRequest *)request {
  if (![self sessionOpen]) {
    [peripheral respondToRequest:request withResult:CBATTErrorRequestNotSupported];
    return;
  }
  if (![request.characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPMetadataUUID]]) {
    [peripheral respondToRequest:request withResult:CBATTErrorRequestNotSupported];
    return;
  }
  [_cond lock];
  NSData *value = _metadataValue;
  [_cond unlock];
  if (request.offset > value.length) {
    [peripheral respondToRequest:request withResult:CBATTErrorInvalidOffset];
    return;
  }
  request.value = [value subdataWithRange:NSMakeRange(request.offset, value.length - request.offset)];
  [peripheral respondToRequest:request withResult:CBATTErrorSuccess];
}

- (void)peripheralManager:(CBPeripheralManager *)peripheral
    didReceiveWriteRequests:(NSArray<CBATTRequest *> *)requests {
  if (requests.count == 0) {
    return;
  }
  // CoreBluetooth requires exactly one response per callback and treats the
  // requests as one atomic unit. Validate them first, then apply all of them
  // and respond once.
  if (![self sessionOpen]) {
    [peripheral respondToRequest:requests.firstObject withResult:CBATTErrorRequestNotSupported];
    return;
  }
  for (CBATTRequest *request in requests) {
    CBUUID *uuid = request.characteristic.UUID;
    if (![uuid isEqual:[CBUUID UUIDWithString:UNBTPUplinkUUID]] &&
        ![uuid isEqual:[CBUUID UUIDWithString:UNBTPControlUUID]]) {
      [peripheral respondToRequest:request withResult:CBATTErrorRequestNotSupported];
      return;
    }
  }
  for (CBATTRequest *request in requests) {
    if ([request.characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPUplinkUUID]]) {
      [_cond lock];
      UNBTPPeripheralLink *link = [self peripheralLinkLocked:request.central create:YES];
      [_cond unlock];
      if (link != nil) {
        [self enqueue:request.value link:link];
      }
      continue;
    }
    [_cond lock];
    UNBTPPeripheralLink *link = [self peripheralLinkLocked:request.central create:YES];
    [_cond unlock];
    if (link != nil) {
      [link controlValue:request.value];
    }
  }
  [peripheral respondToRequest:requests.firstObject withResult:CBATTErrorSuccess];
}

- (void)peripheralManager:(CBPeripheralManager *)peripheral
                   central:(CBCentral *)central
    didSubscribeToCharacteristic:(CBCharacteristic *)characteristic {
  (void)peripheral;
  if (![characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPDownlinkUUID]]) {
    return;
  }
  [_cond lock];
  UNBTPPeripheralLink *link = [self peripheralLinkLocked:central create:YES];
  [_cond unlock];
  [link subscribedNow];
}

- (void)peripheralManager:(CBPeripheralManager *)peripheral
                     central:(CBCentral *)central
    didUnsubscribeFromCharacteristic:(CBCharacteristic *)characteristic {
  (void)peripheral;
  if (![characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTPDownlinkUUID]]) {
    return;
  }
  [_cond lock];
  UNBTPPeripheralLink *link = [self peripheralLinkLocked:central create:NO];
  [_cond unlock];
  if (link != nil) {
    [self failLink:link lost:YES];
  }
}

- (void)peripheralManagerIsReadyToUpdateSubscribers:(CBPeripheralManager *)peripheral {
  (void)peripheral;
  [_cond lock];
  _canNotify = YES;
  [_cond broadcast];
  [_cond unlock];
}

@end

// UNBTPStateCode converts a CoreBluetooth manager state to a bridge state.
static int UNBTPStateCode(CBManagerState state) {
  switch (state) {
    case CBManagerStatePoweredOn:
      return UNBTP_STATE_ON;
    case CBManagerStatePoweredOff:
      return UNBTP_STATE_OFF;
    case CBManagerStateUnsupported:
      return UNBTP_STATE_UNSUPPORTED;
    case CBManagerStateUnauthorized:
      return UNBTP_STATE_UNAUTHORIZED;
    case CBManagerStateResetting:
      return UNBTP_STATE_RESETTING;
    default:
      return UNBTP_STATE_UNKNOWN;
  }
}

// UNBTPCopyString copies a string into a C buffer with a NUL terminator.
static void UNBTPCopyString(NSString *value, char *buf, int cap) {
  if (buf == NULL || cap <= 0) {
    return;
  }
  const char *utf8 = value.UTF8String;
  size_t length = utf8 == NULL ? 0 : strlen(utf8);
  if (length >= (size_t)cap) {
    length = (size_t)cap - 1;
  }
  if (length > 0) {
    memcpy(buf, utf8, length);
  }
  buf[length] = '\0';
}

static UNBTPHost *gHost;
static NSLock *gHostLock;

// UNBTPSharedHost returns the host of the process, creating it on first use.
static UNBTPHost *UNBTPSharedHost(void) {
  static dispatch_once_t once;
  dispatch_once(&once, ^{
    gHostLock = [[NSLock alloc] init];
  });
  [gHostLock lock];
  if (gHost == nil) {
    gHost = [[UNBTPHost alloc] init];
  }
  UNBTPHost *host = gHost;
  [gHostLock unlock];
  return host;
}

void unbtp_state(int *central, int *peripheral) {
  @autoreleasepool {
    [UNBTPSharedHost() snapshotCentral:central peripheral:peripheral];
  }
}

int unbtp_open(const void *metadata, int len, int advertise, int timeout_ms) {
  @autoreleasepool {
    NSData *value = [NSData data];
    if (metadata != NULL && len > 0) {
      value = [NSData dataWithBytes:metadata length:(NSUInteger)len];
    }
    return [UNBTPSharedHost() openWithMetadata:value
                                     advertise:advertise != 0
                                       timeout:timeout_ms];
  }
}

void unbtp_close(void) {
  @autoreleasepool {
    [UNBTPSharedHost() closeSession];
  }
}

int unbtp_set_metadata(const void *metadata, int len) {
  @autoreleasepool {
    NSData *value = [NSData data];
    if (metadata != NULL && len > 0) {
      value = [NSData dataWithBytes:metadata length:(NSUInteger)len];
    }
    [UNBTPSharedHost() setMetadata:value];
    return UNBTP_OK;
  }
}

int unbtp_scan_start(void) {
  @autoreleasepool {
    UNBTPHost *host = UNBTPSharedHost();
    if (![host sessionOpen]) {
      return UNBTP_ERR_CLOSED;
    }
    [host run:^{
      [host startScan];
    }];
    return UNBTP_OK;
  }
}

int unbtp_scan_stop(void) {
  @autoreleasepool {
    UNBTPHost *host = UNBTPSharedHost();
    [host run:^{
      [host stopScan];
    }];
    return UNBTP_OK;
  }
}

int unbtp_next_candidate(char *id, int id_cap, void *metadata, int meta_cap, int *meta_len,
                         int timeout_ms) {
  @autoreleasepool {
    return [UNBTPSharedHost() nextCandidate:id
                                        cap:id_cap
                                   metadata:metadata
                                   metaCap:meta_cap
                                     length:meta_len
                                    timeout:timeout_ms];
  }
}

int unbtp_connect(const char *id, int timeout_ms, int *link_id, int *mtu) {
  @autoreleasepool {
    if (id == NULL) {
      return UNBTP_ERR_LINK;
    }
    return [UNBTPSharedHost() connectPeer:[NSString stringWithUTF8String:id]
                                  timeout:timeout_ms
                                   handle:link_id
                                      mtu:mtu];
  }
}

int unbtp_accept(int timeout_ms, char *id, int id_cap, int *link_id, int *mtu) {
  @autoreleasepool {
    return [UNBTPSharedHost() acceptTimeout:timeout_ms
                                         id:id
                                        cap:id_cap
                                     handle:link_id
                                        mtu:mtu];
  }
}

int unbtp_link_read(int link_id, void *buf, int cap, int timeout_ms) {
  @autoreleasepool {
    return [UNBTPSharedHost() readLink:link_id into:buf cap:cap timeout:timeout_ms];
  }
}

int unbtp_link_write(int link_id, const void *data, int len, int timeout_ms) {
  @autoreleasepool {
    if (data == NULL || len <= 0) {
      return UNBTP_ERR_LINK;
    }
    NSData *value = [NSData dataWithBytes:data length:(NSUInteger)len];
    return [UNBTPSharedHost() writeLink:link_id data:value timeout:timeout_ms];
  }
}

void unbtp_link_close(int link_id) {
  @autoreleasepool {
    [UNBTPSharedHost() closeLink:link_id];
  }
}

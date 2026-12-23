package trust

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"crypto/rand"
	"encoding/hex"
)

const (
	instructionPurpose = "instruction"
	// PurposePermission is a node asking a person. Signed, so that nobody can
	// show a harmless command and have another one approved.
	PurposePermission = "permission"
	// instructionLife bounds how long a Hub can hold an instruction back and
	// still have it carried out.
	instructionLife = 5 * time.Minute
)

// Instruction is one request of a GUI to one run of one node.
type Instruction struct {
	To  string    `json:"to"`
	Run string    `json:"run"`
	ID  string    `json:"id"`
	At  time.Time `json:"at"`
	// Entries is how long a device log the GUI knows. A node that knows less
	// has been kept from hearing of a change, perhaps a revocation.
	Entries int             `json:"entries"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	// Sealed replaces Params where the Hub has no need to read them.
	Sealed []byte `json:"sealed,omitempty"`
}

func randomID() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

func (k *Key) SignInstruction(registry *Registry, node Member, run, method string, params json.RawMessage, private bool) (Signed, error) {
	instruction := Instruction{To: node.Key, Run: run, ID: randomID(), At: time.Now().UTC(), Entries: len(registry.Log()), Method: method}
	if private {
		sealed, err := seal(node.SealKey, params)
		if err != nil {
			return Signed{}, fmt.Errorf("seal instruction: %w", err)
		}
		instruction.Sealed = sealed
	} else {
		instruction.Params = params
	}
	return k.Sign(instructionPurpose, instruction)
}

// PeekInstruction reads an instruction for routing. It proves nothing.
func PeekInstruction(signed Signed) (Instruction, error) {
	var instruction Instruction
	err := json.Unmarshal([]byte(signed.Payload), &instruction)
	return instruction, err
}

const answerPurpose = "answer"

// Answer is what a node says to one instruction. It is signed, so the Hub that
// carries it cannot put, say, another login address in its place.
type Answer struct {
	To     string          `json:"to"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *string         `json:"error,omitempty"`
}

func (k *Key) SignAnswer(instruction Signed, result any, failure error) (Signed, error) {
	answer := Answer{To: instruction.Digest()}
	if failure != nil {
		message := failure.Error()
		answer.Error = &message
	} else {
		raw, err := json.Marshal(result)
		if err != nil {
			return Signed{}, err
		}
		answer.Result = raw
	}
	return k.Sign(answerPurpose, answer)
}

// PeekAnswer reads an answer for the Hub's records. It proves nothing.
func PeekAnswer(signed Signed) (Answer, error) {
	var answer Answer
	err := json.Unmarshal([]byte(signed.Payload), &answer)
	return answer, err
}

// OpenAnswer returns the result of the instruction, or the node's own error.
func OpenAnswer(node Member, instruction, signed Signed) (json.RawMessage, error) {
	var answer Answer
	if err := signed.Open(answerPurpose, &answer); err != nil {
		return nil, fmt.Errorf("%s の返答を確認できません: %w", node.Name, err)
	}
	if signed.Signer != node.Key || answer.To != instruction.Digest() {
		return nil, fmt.Errorf("%s の返答ではないものが届きました", node.Name)
	}
	if answer.Error != nil {
		return nil, errors.New(*answer.Error)
	}
	return answer.Result, nil
}

// ErrBehind means that the node may not know the latest device log.
var ErrBehind = errors.New("この指示に署名した GUI の登録を確認できません")

// Inbox accepts each instruction once. It remembers them only for this run:
// an instruction names the run it is for, so an old one fails after a restart.
type Inbox struct {
	key  *Key
	run  string
	mu   sync.Mutex
	seen map[string]time.Time
}

func NewInbox(key *Key) *Inbox {
	return &Inbox{key: key, run: randomID(), seen: map[string]time.Time{}}
}

func (i *Inbox) Run() string { return i.run }

func (i *Inbox) Accept(registry *Registry, signed Signed) (method string, params json.RawMessage, err error) {
	var instruction Instruction
	if err := signed.Open(instructionPurpose, &instruction); err != nil {
		return "", nil, err
	}
	if !registry.IsGUI(signed.Signer) || instruction.Entries > len(registry.Log()) {
		return "", nil, ErrBehind
	}
	if instruction.To != i.key.ID() {
		return "", nil, fmt.Errorf("この指示は別の PC に宛てたものです")
	}
	if instruction.Run != i.run {
		return "", nil, fmt.Errorf("この PC は再起動しました。もう一度操作してください")
	}
	if age := time.Since(instruction.At); age > instructionLife || age < -instructionLife {
		return "", nil, fmt.Errorf("指示の時刻が %s ずれています。両方の PC の時計を合わせてください", age.Abs().Round(time.Second))
	}
	i.mu.Lock()
	for id, at := range i.seen {
		if time.Since(at) > 2*instructionLife {
			delete(i.seen, id)
		}
	}
	_, repeated := i.seen[instruction.ID]
	i.seen[instruction.ID] = instruction.At
	i.mu.Unlock()
	if repeated {
		return "", nil, fmt.Errorf("この指示はすでに受け取っています")
	}
	if instruction.Sealed == nil {
		return instruction.Method, instruction.Params, nil
	}
	params, err = i.key.unseal(instruction.Sealed)
	if err != nil {
		return "", nil, fmt.Errorf("open sealed instruction: %w", err)
	}
	return instruction.Method, params, nil
}
